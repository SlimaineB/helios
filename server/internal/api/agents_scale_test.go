package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/slim/helios/server/internal/model"
)

func TestListAgentsFiltersPaginatesAndHydrates(t *testing.T) {
	s, st := newTestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	app, err := st.CreateApplication(ctx, model.Application{Name: "web", RepoURL: "https://example.com/web.git", Branch: "main", Path: "site.yml", Vars: "{}"})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	for i, spec := range []struct {
		id, project string
		tags        []string
		seen        time.Time
		state, run  string
	}{
		{"web-1", "prod", []string{"prod", "team-a"}, now, model.StateDrift, model.RunDrift},
		{"web-2", "", []string{"prod"}, now.Add(-time.Hour), model.StateOK, model.RunOK},
		{"web-3", "staging", []string{"staging"}, now, model.StateUnknown, ""},
	} {
		inst, err := st.CreateAgent(ctx, model.Agent{ID: spec.id, Name: spec.id, TokenHash: "tok-" + spec.id, Project: spec.project, Tags: spec.tags})
		if err != nil {
			t.Fatalf("create %s: %v", spec.id, err)
		}
		_ = inst
		if err := st.TouchAgent(ctx, spec.id, "v1", spec.id, "linux", 30, spec.seen); err != nil {
			t.Fatalf("touch %s: %v", spec.id, err)
		}
		if err := st.UpdateAgentState(ctx, spec.id, spec.state, ""); err != nil {
			t.Fatalf("state %s: %v", spec.id, err)
		}
		if err := st.Assign(ctx, spec.id, app.ID); err != nil {
			t.Fatalf("assign %s: %v", spec.id, err)
		}
		if spec.run != "" {
			if _, err := st.CreateRun(ctx, model.Run{AgentID: spec.id, AppID: app.ID, Mode: "check", Status: spec.run, StartedAt: now, FinishedAt: now}); err != nil {
				t.Fatalf("run %s: %v", spec.id, err)
			}
		}
		if i == 2 {
			break
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents?tag=PROD&limit=1&facets=1&stats=1", nil)
	rec := httptest.NewRecorder()
	s.handleListAgents(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: status %d body %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Items  []AgentWithApps      `json:"items"`
		Total  int                  `json:"total"`
		Limit  int                  `json:"limit"`
		Offset int                  `json:"offset"`
		Facets model.AgentFacets    `json:"facets"`
		Stats  model.AgentListStats `json:"stats"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Total != 2 || got.Limit != 1 || len(got.Items) != 1 || got.Items[0].ID != "web-1" {
		t.Fatalf("page = %+v", got)
	}
	if len(got.Items[0].Apps) != 1 || got.Items[0].Apps[0].Application.ID != app.ID || !got.Items[0].Apps[0].HasCheck || got.Items[0].Apps[0].LatestCheck.Status != model.RunDrift {
		t.Fatalf("hydrated apps = %+v", got.Items[0].Apps)
	}
	if got.Stats.Total != 2 || got.Stats.Drift != 1 || got.Stats.Synced != 1 {
		t.Fatalf("stats = %+v", got.Stats)
	}
	if len(got.Facets.Tags) != 3 || len(got.Facets.Apps) != 1 {
		t.Fatalf("facets = %+v", got.Facets)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/agents?project=__global__&facets=1&stats=1", nil)
	rec = httptest.NewRecorder()
	s.handleListAgents(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode global: %v", err)
	}
	if got.Total != 1 || len(got.Items) != 1 || got.Items[0].ID != "web-2" {
		t.Fatalf("global page = %+v", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/agents?online=1&facets=1&stats=1", nil)
	rec = httptest.NewRecorder()
	s.handleListAgents(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode online: %v", err)
	}
	if got.Total != 2 || got.Stats.Offline != 0 {
		t.Fatalf("online page = %+v", got)
	}
}
