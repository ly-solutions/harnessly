package main

import (
	"net/http"
	"net/url"

	"github.com/ly-solutions/harnessly/internal/files"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/gitread"
	"github.com/ly-solutions/harnessly/internal/nodejson"
)

func init() { routeGroups = append(routeGroups, gitRoutes) }

// oldQuery is the request's query as the old handlers read it: Node's querystring, a malformed escape kept as it is
// and a repeated key an array.
func oldQuery(r *http.Request) url.Values { return url.Values(files.RequestQuery(r)) }

// gitRoutes: a commit's changed files and one file's two versions, for the review (slice fsread).
func gitRoutes(d deps) []gate.JSONRoute {
	return []gate.JSONRoute{
		{
			Slice: "fsread",
			Match: func(r *http.Request) bool { return r.Method == http.MethodGet && pathIs(r, platformAPI+"/changes") },
			Compute: func(r *http.Request) (int, any, http.Header) {
				if status, v, h, refused := d.APIRefusal(r); refused {
					return status, v, h
				}
				if status, v, refused := bodyRefusal(r); refused {
					return status, v, nil
				}
				if !d.SessionOK(r) { // a cli-token alone is not a person
					return nodejson.Answer(r, http.StatusForbidden, map[string]string{"error": "Forbidden"}, nil)
				}
				q := oldQuery(r)
				read := gitread.CommitChanges
				if _, one := q["path"]; one || q.Has("oldPath") {
					read = gitread.FileSides // one file's two versions for the review's diff
				}
				status, v := read(q)
				return nodejson.Answer(r, status, v, http.Header{"Cache-Control": {"no-store"}})
			},
		},
	}
}

// bodyRefusal is the old dispatcher's answer to a body it could not read, before any handler ran (a GET's too).
func bodyRefusal(r *http.Request) (int, any, bool) {
	if _, _, status, text := nodejson.ParseBody(r, 1<<20, "1mb"); status != 0 {
		return status, gate.Raw{ContentType: "text/plain", Body: []byte(text)}, true
	}
	return 0, nil, false
}
