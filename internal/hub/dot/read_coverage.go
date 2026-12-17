package dot

import (
	"context"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// OutcomeReadCoverage counts finished event runs, not messages or tool calls.
// One history query can produce several receipts. An empty search may leave
// none, and an OK receipt is not a judgement that the answer was useful.
// NoReceipt, ErrorsOnly and OK partition Runs. The other counters overlap.
type OutcomeReadCoverage struct {
	Outcome        string `json:"outcome"`
	Runs           int    `json:"runs"`
	NoReceipt      int    `json:"noReceipt"`
	ErrorsOnly     int    `json:"errorsOnly"`
	OK             int    `json:"ok"`
	AnyError       int    `json:"anyError"`
	Connector      int    `json:"connector"`
	History        int    `json:"history"`
	Journal        int    `json:"journal"`
	Search         int    `json:"search"`
	MultiTool      int    `json:"multiTool"`
	MultiConnector int    `json:"multiConnector"`
}

// ReadPathCoverage compares two independent signals. Provider telemetry can
// include calls unrelated to reading a source. Zero is inconclusive on a
// machine that does not report tool use. Never return a raw provider label.
type ReadPathCoverage struct {
	OutcomeReadCoverage
	Provider               string `json:"provider"`
	ToolActivity           int    `json:"toolActivity"`
	ActivityWithoutReceipt int    `json:"activityWithoutReceipt"`
	MessageErrors          int    `json:"messageErrors"`
	SearchErrors           int    `json:"searchErrors"`
}

func (c *OutcomeReadCoverage) add(r OutcomeReadCoverage) {
	c.Runs += r.Runs
	c.NoReceipt += r.NoReceipt
	c.ErrorsOnly += r.ErrorsOnly
	c.OK += r.OK
	c.AnyError += r.AnyError
	c.Connector += r.Connector
	c.History += r.History
	c.Journal += r.Journal
	c.Search += r.Search
	c.MultiTool += r.MultiTool
	c.MultiConnector += r.MultiConnector
}

// ReadCoverage joins the outcome ledger to the owner's registered reads as
// of the first outcome. Exclude synthetic source feedback and unrecognised
// tools. Keep all identifiers, tool names, quotes and payloads in the DB.
func (s *Service) ReadCoverage(ctx context.Context, userID string, since time.Time) ([]OutcomeReadCoverage, []ReadPathCoverage, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := s.d.DB.Query(ctx, `WITH outcomes AS (
		SELECT user_id,run_id,MIN(at) AS cutoff,
			CASE WHEN MIN(reason) <> MAX(reason) THEN 'multiple'
				WHEN MAX(reason) IN ('quiet','card','hold','failed','no_effect') THEN MAX(reason)
				ELSE 'other' END AS outcome
		FROM dot_decisions WHERE user_id=? AND decision='outcome' AND at>=? AND at<=?
		GROUP BY user_id,run_id
	), per_run AS (
		SELECT d.user_id,d.outcome,d.run_id,COUNT(e.id) AS receipts,
			MAX(CASE WHEN e.status<>'ok' THEN 1 ELSE 0 END) AS errors,
			MAX(CASE WHEN e.status<>'ok' AND e.tool_name IN ('connector.messages','connector.message','connector.messages-by-id') THEN 1 ELSE 0 END) AS message_errors,
			MAX(CASE WHEN e.status<>'ok' AND e.tool_name IN ('connector.search','search_everywhere','chat_search','event_search') THEN 1 ELSE 0 END) AS search_errors,
			COUNT(DISTINCT CASE WHEN e.status='ok' THEN e.tool_name END) AS tools,
			COUNT(DISTINCT CASE WHEN e.status='ok' AND e.tool_name LIKE 'connector.%' AND e.source_url<>'' THEN e.source_url END) AS connections,
			MAX(CASE WHEN e.status='ok' AND e.tool_name LIKE 'connector.%' THEN 1 ELSE 0 END) AS connector,
			MAX(CASE WHEN e.status='ok' AND e.tool_name='chat_search' THEN 1 ELSE 0 END) AS history_read,
			MAX(CASE WHEN e.status='ok' AND e.tool_name='event_search' THEN 1 ELSE 0 END) AS journal,
			MAX(CASE WHEN e.status='ok' AND e.tool_name='search_everywhere' THEN 1 ELSE 0 END) AS searched
		FROM outcomes d LEFT JOIN dot_run_evidence e ON e.user_id=d.user_id AND e.run_id=d.run_id
			AND e.observed_at<=d.cutoff AND e.source_kind<>'outcome'
			AND (e.tool_name IN ('chat_search','event_search','search_everywhere')
				OR (e.source_kind='connector' AND e.tool_name LIKE 'connector.%'))
		GROUP BY d.user_id,d.outcome,d.run_id
	), tagged AS (
		SELECT p.*, CASE WHEN w.actual_provider IN ('codex','gpt','claude','antigravity','qwen') THEN w.actual_provider ELSE 'unknown' END AS route,
			CASE WHEN c.tool_calls>0 THEN 1 ELSE 0 END AS activity
		FROM per_run p
		LEFT JOIN dot_worker_runs w ON w.user_id=p.user_id AND w.id=p.run_id
		LEFT JOIN dot_costs c ON c.user_id=p.user_id AND c.id='run:'||p.run_id AND c.run_id=p.run_id
	)
	SELECT outcome,COUNT(*),SUM(CASE WHEN receipts=0 THEN 1 ELSE 0 END),
		SUM(CASE WHEN receipts>0 AND tools=0 THEN 1 ELSE 0 END),
		SUM(CASE WHEN tools>0 THEN 1 ELSE 0 END),SUM(errors),SUM(connector),SUM(history_read),SUM(journal),SUM(searched),
		SUM(CASE WHEN tools>1 THEN 1 ELSE 0 END),SUM(CASE WHEN connections>1 THEN 1 ELSE 0 END),
		route,SUM(activity),SUM(CASE WHEN receipts=0 THEN activity ELSE 0 END),SUM(message_errors),SUM(search_errors)
	FROM tagged GROUP BY outcome,route ORDER BY outcome,route`, userID, store.Ms(since), store.Ms(s.d.Now()))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []OutcomeReadCoverage{}
	paths := []ReadPathCoverage{}
	for rows.Next() {
		var c ReadPathCoverage
		if err := rows.Scan(&c.Outcome, &c.Runs, &c.NoReceipt, &c.ErrorsOnly, &c.OK, &c.AnyError,
			&c.Connector, &c.History, &c.Journal, &c.Search, &c.MultiTool, &c.MultiConnector,
			&c.Provider, &c.ToolActivity, &c.ActivityWithoutReceipt, &c.MessageErrors, &c.SearchErrors); err != nil {
			return nil, nil, err
		}
		paths = append(paths, c)
		if len(out) == 0 || out[len(out)-1].Outcome != c.Outcome {
			out = append(out, OutcomeReadCoverage{Outcome: c.Outcome})
		}
		out[len(out)-1].add(c.OutcomeReadCoverage)
	}
	return out, paths, rows.Err()
}
