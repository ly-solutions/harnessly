package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"

	"net/url"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/clients/hubsdk"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A machine may propose a batch and collect its encrypted answer. Only a
// signed-in owner can run it. The machine never supplies a browser identity.
type management struct {
	*Hub
	mux *http.ServeMux
	now func() time.Time
}

const reviewPath = "/api/management/review"
const managementKind = "management"

type proposal struct {
	Owner, Machine, Key string
	Calls               []hubsdk.Call
	Reply               hubproto.ManagementReply
}

func (h *Hub) mountManagement(mux *http.ServeMux, now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	s := management{h, mux, now}
	mux.Handle("POST "+hubproto.ManagementPath, httpx.Handler(s.request))
	mux.Handle("GET "+reviewPath, h.Auth.Require(s.review))
	mux.Handle("POST "+reviewPath, h.Auth.Require(s.review))
}

func (s management) load(ctx context.Context, id string) (store.Challenge, proposal, error) {
	var p proposal
	c, err := s.db.S().ChallengeByID(ctx, store.HashToken("management:"+id))
	if err != nil || c.Kind != managementKind || !s.now().Before(c.ExpiresAt) || json.Unmarshal([]byte(c.Data), &p) != nil {
		return c, p, httpx.ErrNotFound
	}
	return c, p, nil
}

func (s management) request(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil {
		return httpx.Invalid("body", "Слишком большой запрос")
	}
	w.Header().Set("Cache-Control", "no-store")
	m, err := s.Dialer.AdmitManagement(r, raw)
	if err != nil {
		return err
	}
	if m.CreatedBy == "" || m.Holder() != m.CreatedBy {
		return httpx.ErrForbidden
	}
	if ok, wait := s.limiter.Allow("management:"+m.ID, 60, time.Minute); !ok {
		return httpx.RateLimited(int(wait.Seconds()) + 1)
	}
	var req hubproto.ManagementRequest
	if json.Unmarshal(raw, &req) != nil {
		return httpx.Invalid("body", "Некорректный запрос")
	}
	if req.ID != "" {
		c, p, err := s.load(ctx, req.ID)
		if err != nil {
			return err
		}
		if p.Machine != m.ID || p.Owner != m.CreatedBy || p.Key != m.KeyPub {
			return httpx.ErrNotFound
		}
		if p.Reply.State != "pending" {
			ok, err := s.db.S().ConsumeChallenge(ctx, c.ID)
			if err != nil {
				return err
			}
			if !ok {
				return httpx.ErrNotFound
			}
		}
		httpx.WriteJSON(w, 200, p.Reply)
		return nil
	}
	p := proposal{Owner: m.CreatedBy, Machine: m.ID, Key: m.KeyPub, Reply: hubproto.ManagementReply{State: "pending"}}
	if json.Unmarshal(req.Calls, &p.Calls) != nil || len(p.Calls) < 1 || len(p.Calls) > 12 {
		return httpx.Invalid("calls", "Нужно от 1 до 12 операций")
	}
	for _, call := range p.Calls {
		if err := call.Validate(); err != nil {
			return httpx.Invalid("calls", err.Error())
		}
	}
	id := store.NewID()
	now := s.now()
	c := store.Challenge{ID: store.HashToken("management:" + id), Kind: managementKind, Data: mustJSON(p), CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	if err := s.db.S().CreateChallenge(ctx, c); err != nil {
		return err
	}
	httpx.WriteJSON(w, 200, hubproto.ManagementReply{State: "pending", ID: id, URL: strings.TrimRight(s.cfg.PublicURL, "/") + reviewPath + "?id=" + id})
	return nil
}

func (s management) review(w http.ResponseWriter, r *http.Request, user *auth.Principal) error {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	ctx := r.Context()
	id := r.URL.Query().Get("id")
	c, p, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if p.Owner != user.User.ID || c.Attempts != 0 {
		return httpx.ErrNotFound
	}
	m, err := s.db.S().MachineByID(ctx, p.Machine)
	if err != nil || m.CreatedBy != p.Owner || m.Holder() != p.Owner || m.KeyPub != p.Key || m.DisabledAt != nil || m.RevokedAt != nil {
		return httpx.ErrForbidden
	}
	if r.Method == "GET" {
		nonce := store.NewID()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		pretty, err := json.MarshalIndent(p.Calls, "", "  ")
		if err != nil {
			return err
		}
		return reviewPage.Execute(w, map[string]string{"Email": user.User.Email, "Machine": m.Name, "ID": m.ID, "Calls": string(pretty), "Nonce": nonce})
	}
	var decision struct {
		Allow *bool `json:"allow"`
	}
	if err := httpx.Decode(r, &decision); err != nil {
		return err
	}
	if decision.Allow == nil {
		return httpx.Invalid("allow", "Подтвердите или отклоните")
	}
	pub, err := base64.StdEncoding.DecodeString(m.EncPub)
	if err != nil || len(pub) != 32 {
		return httpx.ErrForbidden
	}
	// One winner across all replicas, even on a double click. Never retry a
	// partially executed batch after a disconnect or a failure to save its answer.
	_, ok, err := s.db.S().TakeAttempt(ctx, c.ID, 1)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound
	}
	p.Reply.State = "declined"
	if *decision.Allow {
		result := hubsdk.Response{State: "done"}
		for _, call := range p.Calls {
			item := s.execute(r, call)
			result.Results = append(result.Results, item)
			path, _, _ := strings.Cut(call.Path, "?")
			s.Auth.Audit(ctx, p.Owner, "management_call", r, fmt.Sprintf("%s %s %s %d", m.ID, call.Method, path, item.Status))
			if item.Status < 200 || item.Status >= 300 {
				break
			}
		}
		sealed, err := hubproto.SealSecret(pub, m.ID, "management:"+id, []byte(mustJSON(result)))
		if err != nil {
			p.Reply.State = "result_too_large"
		} else {
			p.Reply = hubproto.ManagementReply{State: "done", Sealed: sealed}
		}
	}
	p.Calls = nil
	ok, err = s.db.S().SetChallengeData(ctx, c.ID, mustJSON(p))
	if err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound
	}
	httpx.WriteJSON(w, 200, map[string]string{"state": p.Reply.State})
	return nil
}

// Limit the memory retained from a VM even when it sends a large reply.
type managementOutput struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	overflow bool
}

func (o *managementOutput) Header() http.Header    { return o.header }
func (o *managementOutput) WriteHeader(status int) { o.status = status }
func (o *managementOutput) Write(data []byte) (int, error) {
	if o.overflow || len(data) > 256<<10-o.body.Len() {
		o.overflow = true
		return 0, io.ErrShortWrite
	}
	return o.body.Write(data)
}
func (o *managementOutput) Flush() {}

// Dispatch only the reviewed operation. Use the approving browser's session
// and the normal route's own authorization, including the VM proxy ACL.
func (s management) execute(r *http.Request, call hubsdk.Call) hubsdk.Result {
	if call.Validate() != nil {
		return hubsdk.Result{Status: 400}
	}
	req := r.Clone(r.Context())
	req.Method = call.Method
	target, err := url.ParseRequestURI(call.Path)
	req.URL = target
	if err != nil {
		return hubsdk.Result{Status: 400}
	}
	req.RequestURI = call.Path
	req.Body = io.NopCloser(bytes.NewReader(call.Body))
	req.ContentLength = int64(len(call.Body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Del("Content-Length")
	req.Header.Del("Accept-Encoding")
	req.Header.Del("If-None-Match")
	out := &managementOutput{header: make(http.Header), status: 200}
	s.mux.ServeHTTP(out, req)
	result := hubsdk.Result{Status: out.status}
	if out.overflow {
		return hubsdk.Result{Status: 502, Body: json.RawMessage(`{"error":"response_too_large","check_before_retry":true}`)}
	}
	if json.Valid(out.body.Bytes()) {
		result.Body = out.body.Bytes()
	} else if out.body.Len() != 0 {
		result.Status = 502
		result.Body = json.RawMessage(`{"error":"non_json_response"}`)
	}
	return result
}

var reviewPage = template.Must(template.New("management").Parse(`<!doctype html>
<html lang="ru"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Запрос агента · Harnessly</title>
<style>body{font:17px/1.5 system-ui;max-width:48rem;margin:auto;padding:2rem;color:#192437}pre{padding:1rem;background:#f2f5fa;white-space:pre-wrap;overflow-wrap:anywhere;font-size:14px}button{font:inherit;border:0;border-radius:8px;padding:.65rem 1rem;margin:4px;cursor:pointer}#yes{background:#234ec8;color:white}</style>
<h1>Запрос агента</h1><p>Вы вошли как <b>{{.Email}}</b>. Результат получит агент на машине <b>{{.Machine}}</b> ({{.ID}}). На общей машине данные могут стать доступны другим пользователям.</p>
<p>Проверьте все операции. Они выполнятся по порядку с вашими правами до первой ошибки. Уже выполненные изменения сохранятся.</p>
<pre>{{.Calls}}</pre><div id="actions"><button id="no">Отклонить</button><button id="yes">Разрешить один раз</button></div>
<p role="status" id="msg"></p>
<script nonce="{{.Nonce}}">
async function decide(allow){
 document.querySelector('#actions').hidden=true
 const msg=document.querySelector('#msg')
 msg.textContent='Обработка…'
 try{
 const res=await fetch(location.href,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({allow})})
 if(!res.ok)throw Error()
 const data=await res.json()
 msg.textContent=data.state==='declined'?'Запрос отклонён.':data.state==='done'?'Агент может получить результаты. Статус каждой операции будет в чате.':'Ответ слишком большой. Проверьте изменения перед повтором.'
 }catch{msg.textContent='Не удалось узнать результат. Проверьте состояние в хабе перед повтором.'}
}
document.querySelector('#yes').onclick=()=>decide(true)
document.querySelector('#no').onclick=()=>decide(false)
</script></html>`))
