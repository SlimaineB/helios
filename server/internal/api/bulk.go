package api

import (
	"errors"
	"net/http"

	"github.com/slim/helios/server/internal/metrics"
	"github.com/slim/helios/server/internal/model"
	"github.com/slim/helios/server/internal/store"
)

type bulkCommandError struct {
	AgentID string `json:"agent_id"`
	Error   string `json:"error"`
}

type bulkCommandResult struct {
	Queued  int                `json:"queued"`
	Skipped int                `json:"skipped"`
	Errors  []bulkCommandError `json:"errors,omitempty"`
}

// handleBulkCommands queues a check or apply for every application assigned to
// the selected agents. It is intentionally best-effort: one forbidden or
// missing host must not prevent the rest of the batch from being queued.
func (s *Server) handleBulkCommands(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action   string   `json:"action"`
		AgentIDs []string `json:"agent_ids"`
		AppID    int64    `json:"app_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if body.Action != model.ActionCheck && body.Action != model.ActionApply {
		writeErr(w, http.StatusBadRequest, "action must be check|apply")
		return
	}
	if len(body.AgentIDs) == 0 {
		writeErr(w, http.StatusBadRequest, "agent_ids is required")
		return
	}
	if len(body.AgentIDs) > 200 {
		writeErr(w, http.StatusBadRequest, "at most 200 agents per batch")
		return
	}
	seen := make(map[string]bool, len(body.AgentIDs))
	out := bulkCommandResult{}
	for _, id := range body.AgentIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		inst, err := s.store.GetAgent(r.Context(), id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				out.Errors = append(out.Errors, bulkCommandError{AgentID: id, Error: "agent not found"})
				continue
			}
			out.Errors = append(out.Errors, bulkCommandError{AgentID: id, Error: err.Error()})
			continue
		}
		if !s.allow(r, "commands.create", inst.Project) {
			out.Errors = append(out.Errors, bulkCommandError{AgentID: id, Error: "forbidden: project scope " + inst.Project})
			continue
		}
		assignments, err := s.store.ListAssignments(r.Context(), id)
		if err != nil {
			out.Errors = append(out.Errors, bulkCommandError{AgentID: id, Error: err.Error()})
			continue
		}
		if body.AppID > 0 {
			scoped := assignments[:0]
			for _, a := range assignments {
				if a.AppID == body.AppID {
					scoped = append(scoped, a)
				}
			}
			assignments = scoped
		}
		if len(assignments) == 0 {
			out.Skipped++
			continue
		}
		for _, a := range assignments {
			if body.Action == model.ActionApply && s.frozen(r.Context(), a.AppID) {
				metrics.Frozen(a.AppID)
				out.Skipped++
				continue
			}
			if _, err := s.store.CreateCommand(r.Context(), model.Command{
				AgentID: id,
				AppID:   a.AppID,
				Action:  body.Action,
			}); err != nil {
				out.Errors = append(out.Errors, bulkCommandError{AgentID: id, Error: err.Error()})
				break
			}
			out.Queued++
		}
		s.publishEvent(hubEvent{Type: "command", AgentID: id, Mode: body.Action, Status: model.CmdPending})
	}
	writeJSON(w, http.StatusOK, out)
}
