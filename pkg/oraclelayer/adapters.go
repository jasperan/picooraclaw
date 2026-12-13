// PicoOraClaw - Oracle AI Database layer.
//
// Adapters bridging pkg/oracle stores to the agent tool interfaces
// (moved verbatim from the pre-sync cmd/picooraclaw/main.go).

package oraclelayer

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jasperan/picooraclaw/pkg/agent"
	oracledb "github.com/jasperan/picooraclaw/pkg/oracle"
	"github.com/jasperan/picooraclaw/pkg/tools"
)

// brainAdapter adapts oracle analytics to the tools.Brain interface.
type brainAdapter struct {
	db      *sql.DB
	agentID string
}

func (a *brainAdapter) Report(topic string, days int) (string, error) {
	var report *oracledb.AnalyticsReport
	var err error
	switch topic {
	case "activity":
		report, err = oracledb.ActivityReport(a.db, a.agentID, days)
	case "topics":
		report, err = oracledb.TopicReport(a.db, a.agentID, days, 15)
	case "tools":
		report, err = oracledb.ToolReport(a.db, a.agentID)
	case "channels":
		report, err = oracledb.ChannelReport(a.db, a.agentID, days)
	case "sessions":
		report, err = oracledb.SessionReport(a.db, a.agentID, 10)
	case "week", "digest":
		report, err = oracledb.Digest(a.db, a.agentID, days)
	default:
		return "", fmt.Errorf("unknown topic %q", topic)
	}
	if err != nil {
		return "", err
	}
	return report.Render(), nil
}

// episodeSink adapts agent.Episode to the oracle EpisodeStore.
type episodeSink struct {
	store *oracledb.EpisodeStore
}

func (s *episodeSink) SaveEpisode(ep agent.Episode) error {
	return s.store.Save(&oracledb.Episode{
		SessionKey: ep.SessionID,
		Goal:       ep.Goal,
		Trajectory: ep.Trajectory,
		Outcome:    ep.Outcome,
		Status:     ep.Status,
		DurationMS: ep.DurationMS,
	})
}

// codeGraphAdapter adapts oracle.CodeGraphStore to tools.CodeSearcher.
type codeGraphAdapter struct {
	store *oracledb.CodeGraphStore
}

func (a *codeGraphAdapter) SearchNL(repo, query string, limit int) ([]tools.CodeSearchHit, error) {
	hits, err := a.store.SearchNL(repo, query, limit)
	return toToolHits(hits), err
}

func (a *codeGraphAdapter) CallersOf(repo, symbol string, depth, limit int) ([]tools.CodeSearchHit, error) {
	hits, err := a.store.CallersOf(repo, symbol, depth, limit)
	return toToolHits(hits), err
}

func (a *codeGraphAdapter) CalleesOf(repo, symbol string, depth, limit int) ([]tools.CodeSearchHit, error) {
	hits, err := a.store.CalleesOf(repo, symbol, depth, limit)
	return toToolHits(hits), err
}

func toToolHits(hits []oracledb.CodeSearchHit) []tools.CodeSearchHit {
	out := make([]tools.CodeSearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, tools.CodeSearchHit{
			NodeID:    h.NodeID,
			Kind:      h.Kind,
			Name:      h.Name,
			Path:      h.Path,
			Line:      h.Line,
			Signature: h.Signature,
			Doc:       h.Doc,
			Score:     h.Score,
		})
	}
	return out
}

// recallAdapter adapts oracle stores to the tools.Recaller interface.
type recallAdapter struct {
	store       *oracledb.MemoryStore
	transcripts *oracledb.TranscriptStore
	episodes    *oracledb.EpisodeStore
}

func (a *recallAdapter) Recall(query string, maxResults int) ([]tools.RecallResult, error) {
	return a.RecallEx(tools.RecallRequest{
		Query:      query,
		MaxResults: maxResults,
		Lexical:    true,
		Scope:      "memories",
	})
}

func (a *recallAdapter) RecallEx(req tools.RecallRequest) ([]tools.RecallResult, error) {
	switch req.Scope {
	case "transcripts":
		if a.transcripts == nil {
			return nil, fmt.Errorf("transcript search not available")
		}
		rows, err := a.transcripts.RecallTranscripts(req.Query, req.MaxResults)
		if err != nil {
			return nil, err
		}
		results := make([]tools.RecallResult, 0, len(rows))
		for _, r := range rows {
			results = append(results, tools.RecallResult{
				MemoryID:   fmt.Sprintf("t%d", r.ID),
				Text:       r.Text,
				Importance: 0.5,
				Category:   r.SessionKey + "/" + r.Role,
				Score:      r.Score,
			})
		}
		return results, nil
	case "episodes":
		return recallEpisodesEx(a, req)
	default:
		oracleResults, err := a.store.RecallOpts(req.Query, req.MaxResults, oracledb.RecallOptions{
			Category: req.Category,
			Days:     req.Days,
			Lexical:  req.Lexical,
		})
		if err != nil {
			return nil, err
		}
		results := make([]tools.RecallResult, len(oracleResults))
		for i, r := range oracleResults {
			results[i] = tools.RecallResult{
				MemoryID:   r.MemoryID,
				Text:       r.Text,
				Importance: r.Importance,
				Category:   r.Category,
				Score:      r.Score,
			}
		}
		return results, nil
	}
}

// recallEpisodesEx replays past problem-solving runs (Spec 02).
func recallEpisodesEx(a *recallAdapter, req tools.RecallRequest) ([]tools.RecallResult, error) {
	if a.episodes == nil {
		return nil, fmt.Errorf("episode search not available (Oracle disabled?)")
	}
	rows, err := a.episodes.RecallEpisodes(req.Query, req.MaxResults)
	if err != nil {
		return nil, err
	}
	results := make([]tools.RecallResult, 0, len(rows))
	for _, r := range rows {
		// Compact replay card: goal + step summary + outcome.
		var steps []string
		for _, t := range splitTrajectory(r.Trajectory) {
			steps = append(steps, t)
		}
		stepLine := "steps: " + strings.Join(steps, "; ")
		if len(stepLine) > 600 {
			stepLine = stepLine[:600] + "…"
		}
		text := fmt.Sprintf("goal: %s\n%s\noutcome: %s (status=%s, %dms)",
			truncateStr(r.Goal, 200), stepLine, truncateStr(r.Outcome, 300), r.Status, r.DurationMS)
		results = append(results, tools.RecallResult{
			MemoryID:   r.ID,
			Text:       text,
			Importance: r.Importance,
			Category:   "episode/" + r.Status,
			Score:      r.Score,
		})
	}
	return results, nil
}

// splitTrajectory extracts "tool(ok)" lines from the episode trajectory JSON.
func splitTrajectory(traj string) []string {
	var events []map[string]interface{}
	if err := json.Unmarshal([]byte(traj), &events); err != nil {
		return nil
	}
	out := make([]string, 0, len(events))
	for _, ev := range events {
		tool, _ := ev["tool"].(string)
		if tool == "" {
			continue
		}
		ok, _ := ev["ok"].(bool)
		mark := "✗"
		if ok {
			mark = "✓"
		}
		out = append(out, mark+" "+tool)
	}
	return out
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// SplitTrajectory extracts "✓ tool" / "✗ tool" steps from an episode trajectory.
func SplitTrajectory(traj string) []string { return splitTrajectory(traj) }

// TruncateStr truncates s to n runes, appending an ellipsis.
func TruncateStr(s string, n int) string { return truncateStr(s, n) }

// NewCodeGraphAdapter adapts an Oracle code graph store to tools.CodeSearcher.
func NewCodeGraphAdapter(store *oracledb.CodeGraphStore) tools.CodeSearcher {
	return &codeGraphAdapter{store: store}
}
