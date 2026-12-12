package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/slim/helios/server/internal/auth"
	"github.com/slim/helios/server/internal/metrics"
	"github.com/slim/helios/server/internal/model"
	"github.com/slim/helios/server/internal/store"
)

type ctxKey int

const (
	ctxAgent ctxKey = iota
	ctxToken
)

func (s *Server) routes() {
	m := s.mux

	// Health is public (probes).
	m.HandleFunc("GET /api/v1/health", s.handleHealth)
	m.HandleFunc("GET /metrics", metrics.Handler())

	// Agent tarballs are public so hosts can bootstrap without a hub login.
	m.HandleFunc("GET /downloads/{name}", s.handleDownload)

	// Operator authentication surface (public entry points).
	m.HandleFunc("GET /api/v1/auth/realm", s.handleRealm)
	m.HandleFunc("GET /api/v1/auth/login", s.handleLogin)
	m.HandleFunc("GET /api/v1/auth/callback", s.handleCallback)
	m.HandleFunc("GET /api/v1/auth/logout", s.handleLogout)
	m.HandleFunc("GET /api/v1/auth/me", s.handleMe)

	// Operator / UI — each route declares the RBAC operation it needs.
	m.HandleFunc("GET /api/v1/events", s.op("events.get", s.handleEvents))
	m.HandleFunc("GET /api/v1/settings", s.op("settings.get", s.handleSettings))
	m.HandleFunc("PUT /api/v1/settings/scanning", s.op("settings.update", s.handleUpdateScanning))
	m.HandleFunc("POST /api/v1/settings/webhook/test", s.op("settings.update", s.handleTestWebhook))

	// DB-managed RBAC (the YAML file is only a first-run bootstrap).
	m.HandleFunc("GET /api/v1/rbac", s.op("rbac.get", s.handleGetRBAC))
	m.HandleFunc("DELETE /api/v1/rbac", s.op("rbac.update", s.handleResetRBAC))
	m.HandleFunc("POST /api/v1/rbac/policies", s.op("rbac.update", s.handleCreateRBACPolicy))
	m.HandleFunc("DELETE /api/v1/rbac/policies/{id}", s.op("rbac.update", s.handleDeleteRBACPolicy))
	m.HandleFunc("POST /api/v1/rbac/bindings", s.op("rbac.update", s.handleCreateRBACBinding))
	m.HandleFunc("DELETE /api/v1/rbac/bindings/{id}", s.op("rbac.update", s.handleDeleteRBACBinding))

	m.HandleFunc("GET /api/v1/downloads", s.op("agents.get", s.handleListDownloads))
	m.HandleFunc("GET /api/v1/agents", s.op("agents.get", s.handleListAgents))
	m.HandleFunc("GET /api/v1/overview", s.op("agents.get", s.handleOverview))
	m.HandleFunc("GET /api/v1/drift", s.op("agents.get", s.handleListDrift))
	m.HandleFunc("POST /api/v1/agents", s.op("agents.create", s.handleCreateAgent))
	m.HandleFunc("GET /api/v1/agents/{id}", s.op("agents.get", s.handleGetAgent))
	m.HandleFunc("PUT /api/v1/agents/{id}", s.op("agents.update", s.handleUpdateAgent))
	m.HandleFunc("DELETE /api/v1/agents/{id}", s.op("agents.delete", s.handleDeleteAgent))
	m.HandleFunc("PUT /api/v1/agents/{id}/autoheal", s.op("agents.update", s.handleSetAgentAutoHeal))
	m.HandleFunc("POST /api/v1/agents/{id}/assign", s.op("agents.update", s.handleAssign))
	m.HandleFunc("DELETE /api/v1/agents/{id}/assign/{appId}", s.op("agents.update", s.handleUnassign))
	m.HandleFunc("PUT /api/v1/agents/{id}/assign/{appId}/autoheal", s.op("agents.update", s.handleSetAutoHeal))
	m.HandleFunc("PUT /api/v1/agents/{id}/assign/{appId}/revision", s.op("agents.update", s.handleSetRevision))
	m.HandleFunc("POST /api/v1/agents/{id}/{action}", s.op("commands.create", s.handleCreateAgentCommand))
	m.HandleFunc("POST /api/v1/bulk/commands", s.op("commands.create", s.handleBulkCommands))
	m.HandleFunc("GET /api/v1/agents/{id}/runs", s.op("runs.get", s.handleListRuns))
	m.HandleFunc("GET /api/v1/runs/{runId}/log", s.op("runs.get", s.handleRunLog))

	m.HandleFunc("GET /api/v1/applications", s.op("applications.get", s.handleListApplications))
	m.HandleFunc("GET /api/v1/applications/{appId}", s.op("applications.get", s.handleGetApplication))
	m.HandleFunc("GET /api/v1/applications/{appId}/inventory", s.op("applications.get", s.handleApplicationInventory))
	m.HandleFunc("PUT /api/v1/applications/{appId}/inventory", s.op("applications.update", s.handleUpdateApplicationInventory))
	m.HandleFunc("DELETE /api/v1/applications/{appId}/inventory", s.op("applications.update", s.handleResetApplicationInventory))
	m.HandleFunc("GET /api/v1/application-stats", s.op("applications.get", s.handleApplicationStats))
	m.HandleFunc("POST /api/v1/applications/{appId}/run", s.op("commands.create", s.handleRunApplication))
	m.HandleFunc("POST /api/v1/applications", s.op("applications.create", s.handleCreateApplication))
	m.HandleFunc("PUT /api/v1/applications/{appId}", s.op("applications.update", s.handleUpdateApplication))
	m.HandleFunc("DELETE /api/v1/applications/{appId}", s.op("applications.delete", s.handleDeleteApplication))
	m.HandleFunc("GET /api/v1/applications/{appId}/runs", s.op("runs.get", s.handleListApplicationRuns))

	// Variables (app defaults + per-assignment host overrides); secrets write-only.
	m.HandleFunc("GET /api/v1/applications/{appId}/variables", s.op("applications.get", s.handleListAppVariables))
	m.HandleFunc("PUT /api/v1/applications/{appId}/variables", s.op("applications.update", s.handleUpdateAppVariables))
	m.HandleFunc("PUT /api/v1/applications/{appId}/autoheal", s.op("applications.update", s.handleSetApplicationAutoHeal))
	m.HandleFunc("GET /api/v1/agents/{id}/assign/{appId}/variables", s.op("agents.get", s.handleListAssignedVariables))
	m.HandleFunc("PUT /api/v1/agents/{id}/assign/{appId}/variables", s.op("agents.update", s.handleUpdateAssignedVariables))

	m.HandleFunc("GET /api/v1/audit", s.op("audit.get", s.handleListAudit))

	m.HandleFunc("GET /api/v1/projects", s.op("projects.get", s.handleListProjects))
	m.HandleFunc("POST /api/v1/projects", s.op("projects.create", s.handleCreateProject))
	m.HandleFunc("PUT /api/v1/projects/{projectId}", s.op("projects.update", s.handleUpdateProject))
	m.HandleFunc("DELETE /api/v1/projects/{projectId}", s.op("projects.delete", s.handleDeleteProject))

	m.HandleFunc("GET /api/v1/regions", s.op("regions.get", s.handleListRegions))
	m.HandleFunc("POST /api/v1/regions", s.op("regions.create", s.handleCreateRegion))
	m.HandleFunc("PUT /api/v1/regions/{regionId}", s.op("regions.update", s.handleUpdateRegion))
	m.HandleFunc("DELETE /api/v1/regions/{regionId}", s.op("regions.delete", s.handleDeleteRegion))

	m.HandleFunc("GET /api/v1/sync-lock", s.op("windows.get", s.handleGetSyncLock))
	m.HandleFunc("PUT /api/v1/sync-lock", s.op("windows.update", s.handleSetSyncLock))
	m.HandleFunc("GET /api/v1/sync-windows", s.op("windows.get", s.handleListSyncWindows))
	m.HandleFunc("POST /api/v1/sync-windows", s.op("windows.create", s.handleCreateSyncWindow))
	m.HandleFunc("PUT /api/v1/sync-windows/{windowId}", s.op("windows.update", s.handleUpdateSyncWindow))
	m.HandleFunc("DELETE /api/v1/sync-windows/{windowId}", s.op("windows.delete", s.handleDeleteSyncWindow))

	m.HandleFunc("GET /api/v1/repositories", s.op("repositories.get", s.handleListRepositories))
	m.HandleFunc("POST /api/v1/repositories", s.op("repositories.create", s.handleCreateRepository))
	m.HandleFunc("PUT /api/v1/repositories/{repoId}", s.op("repositories.update", s.handleUpdateRepository))
	m.HandleFunc("POST /api/v1/repositories/{repoId}/check", s.op("repositories.get", s.handleCheckRepository))
	m.HandleFunc("DELETE /api/v1/repositories/{repoId}", s.op("repositories.delete", s.handleDeleteRepository))

	m.HandleFunc("GET /api/v1/config-repos", s.op("configrepos.get", s.handleListConfigRepos))
	m.HandleFunc("POST /api/v1/config-repos", s.op("configrepos.create", s.handleCreateConfigRepo))
	m.HandleFunc("PUT /api/v1/config-repos/{repoId}", s.op("configrepos.update", s.handleUpdateConfigRepo))
	m.HandleFunc("DELETE /api/v1/config-repos/{repoId}", s.op("configrepos.delete", s.handleDeleteConfigRepo))
	m.HandleFunc("POST /api/v1/config-repos/{repoId}/sync", s.op("configrepos.sync", s.handleSyncConfigRepo))

	// Agent (bearer-token authenticated, unchanged)
	m.HandleFunc("POST /api/v1/agent/checkin", s.agentAuth(s.handleCheckin))
	m.HandleFunc("POST /api/v1/agent/heartbeat", s.agentAuth(s.handleHeartbeat))
	m.HandleFunc("GET /api/v1/agent/commands/pending", s.agentAuth(s.handlePendingCommands))
	m.HandleFunc("GET /api/v1/agent/apps/{appId}/snapshot", s.agentAuth(s.handleAgentSnapshot))
	m.HandleFunc("POST /api/v1/agent/status", s.agentAuth(s.handleStatus))
	m.HandleFunc("POST /api/v1/agent/commands/{cmdId}/result", s.agentAuth(s.handleCommandResult))
}

// agentAuth authenticates the agent bearer token and resolves the agent.
func (s *Server) agentAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			writeErr(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		token := strings.TrimPrefix(header, "Bearer ")
		inst, err := s.store.GetAgentByToken(r.Context(), auth.Hash(token))
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeErr(w, http.StatusUnauthorized, "invalid token")
				return
			}
			s.internalError(w, r, err)
			return
		}
		ctx := context.WithValue(r.Context(), ctxAgent, inst)
		ctx = context.WithValue(ctx, ctxToken, token)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) handleCommandResult(w http.ResponseWriter, r *http.Request) {
	inst := r.Context().Value(ctxAgent).(model.Agent)
	cmdID, err := parseCmdID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid command id")
		return
	}
	var body struct {
		Status string `json:"status"`
		Result string `json:"result"`
		Commit string `json:"commit,omitempty"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if body.Status != model.CmdDone && body.Status != model.CmdFailed {
		writeErr(w, http.StatusBadRequest, "status must be done|failed")
		return
	}
	if err := s.store.CompleteCommand(r.Context(), inst.ID, cmdID, body.Status, body.Result, body.Commit); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "command not found")
			return
		}
		s.internalError(w, r, err)
		return
	}
	s.publishEvent(hubEvent{Type: "command", AgentID: inst.ID, Status: body.Status})
	// A completed apply should refresh the check state afterwards.
	if body.Status == model.CmdDone {
		if err := s.refreshAgentState(r.Context(), inst); err != nil {
			s.log.Warn("failed to refresh agent state", "error", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func parseCmdID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("cmdId"), 10, 64)
}
