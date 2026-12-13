package agent

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	runtimeevents "github.com/jasperan/picooraclaw/pkg/events"
)

type memEpisodeSink struct {
	mu       sync.Mutex
	episodes []Episode
}

func (s *memEpisodeSink) SaveEpisode(ep Episode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.episodes = append(s.episodes, ep)
	return nil
}

func turnEvent(kind runtimeevents.Kind, turnID string, payload any) runtimeevents.Event {
	return runtimeevents.Event{
		Kind:    kind,
		Scope:   runtimeevents.Scope{SessionKey: "sess-1", TurnID: turnID},
		Payload: payload,
	}
}

func TestEpisodeRecorder_RecordsToolTurn(t *testing.T) {
	sink := &memEpisodeSink{}
	r := NewEpisodeRecorder(sink)

	r.HandleEvent(turnEvent(runtimeevents.KindAgentToolExecStart, "t1",
		ToolExecStartPayload{Tool: "recall", Arguments: map[string]any{"query": "coffee"}}))
	r.HandleEvent(turnEvent(runtimeevents.KindAgentTurnEnd, "t1", TurnEndPayload{
		Status:         TurnEndStatusCompleted,
		UserMessage:    "what coffee do I like?",
		FinalContent:   "You like flat whites.",
		Duration:       1500 * time.Millisecond,
		ToolExecutions: []ToolExecutionRecord{{Name: "recall", Success: true}},
	}))

	if len(sink.episodes) != 1 {
		t.Fatalf("episodes = %d, want 1", len(sink.episodes))
	}
	ep := sink.episodes[0]
	if ep.SessionID != "sess-1" || ep.Status != "success" || ep.DurationMS != 1500 {
		t.Fatalf("unexpected episode: %+v", ep)
	}
	var steps []episodeToolStep
	if err := json.Unmarshal([]byte(ep.Trajectory), &steps); err != nil {
		t.Fatalf("trajectory not JSON: %v", err)
	}
	if len(steps) != 1 || steps[0].Tool != "recall" || steps[0].Args["query"] != "coffee" {
		t.Fatalf("unexpected trajectory: %+v", steps)
	}
}

func TestEpisodeRecorder_SkipsNoiseAndSubTurns(t *testing.T) {
	sink := &memEpisodeSink{}
	r := NewEpisodeRecorder(sink)

	// No tools: not worth replaying.
	r.HandleEvent(turnEvent(runtimeevents.KindAgentTurnEnd, "t1", TurnEndPayload{
		Status: TurnEndStatusCompleted, UserMessage: "hi",
	}))
	// Sub-turn: belongs to the parent episode.
	sub := turnEvent(runtimeevents.KindAgentTurnEnd, "t2", TurnEndPayload{
		Status: TurnEndStatusCompleted, UserMessage: "child",
		ToolExecutions: []ToolExecutionRecord{{Name: "exec", Success: true}},
	})
	sub.Correlation.ParentTurnID = "t0"
	r.HandleEvent(sub)

	if len(sink.episodes) != 0 {
		t.Fatalf("episodes = %d, want 0", len(sink.episodes))
	}
}

func TestEpisodeRecorder_FailedAndInterrupted(t *testing.T) {
	sink := &memEpisodeSink{}
	r := NewEpisodeRecorder(sink)

	r.HandleEvent(turnEvent(runtimeevents.KindAgentTurnEnd, "t1", TurnEndPayload{
		Status: TurnEndStatusCompleted, UserMessage: "run it",
		ToolExecutions: []ToolExecutionRecord{{Name: "exec", Success: false, ErrorSummary: "exit 1"}},
	}))
	r.HandleEvent(turnEvent(runtimeevents.KindAgentTurnEnd, "t2", TurnEndPayload{
		Status: TurnEndStatusAborted, UserMessage: "stop",
		ToolExecutions: []ToolExecutionRecord{{Name: "exec", Success: true}},
	}))

	if len(sink.episodes) != 2 {
		t.Fatalf("episodes = %d, want 2", len(sink.episodes))
	}
	if sink.episodes[0].Status != "failed" || sink.episodes[1].Status != "interrupted" {
		t.Fatalf("statuses = %q, %q", sink.episodes[0].Status, sink.episodes[1].Status)
	}
}

func TestEpisodeRecorder_NilSinkIsNoop(t *testing.T) {
	r := NewEpisodeRecorder(nil)
	r.HandleEvent(turnEvent(runtimeevents.KindAgentTurnEnd, "t1", TurnEndPayload{UserMessage: "x"}))
}
