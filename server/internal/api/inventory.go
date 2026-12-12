package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/slim/helios/server/internal/gitops"
	"github.com/slim/helios/server/internal/inventory"
	"github.com/slim/helios/server/internal/model"
	"github.com/slim/helios/server/internal/repocache"
	"github.com/slim/helios/server/internal/store"
)

const redactedValue = "••••••"

type applicationInventory struct {
	Enabled         bool              `json:"enabled"`
	Source          string            `json:"source"`
	InventorySource string            `json:"inventory_source"`
	Editable        bool              `json:"editable"`
	Overridden      bool              `json:"overridden,omitempty"`
	Commit          string            `json:"commit,omitempty"`
	Groups          []inventory.Group `json:"groups"`
	Warnings        []string          `json:"warnings"`
	Dynamic         bool              `json:"dynamic,omitempty"`
	DynamicFiles    []string          `json:"dynamic_files,omitempty"`
}

// handleApplicationInventory parses the application's static Ansible inventory
// from the repo snapshot cache so operators can inspect it and pick hosts. For
// repo inventories, an optional Helios-managed override stored in InventoryData
// replaces the parsed groups.
func (s *Server) handleApplicationInventory(w http.ResponseWriter, r *http.Request) {
	id, ok := appIDParam(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "missing app id")
		return
	}
	app, err := s.store.GetApplication(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "application not found")
			return
		}
		s.internalError(w, r, err)
		return
	}
	if !s.requireObject(w, r, "applications.get", app.Project) {
		return
	}

	out := applicationInventory{
		Source:          app.InventoryPath,
		InventorySource: app.InventorySource,
		Groups:          []inventory.Group{},
		Warnings:        []string{},
	}
	if out.InventorySource == "" {
		out.InventorySource = model.InventorySourceRepo
	}
	out.Editable = s.allow(r, "applications.update", app.Project)

	if out.InventorySource == model.InventorySourceHub {
		out.Enabled = true
		parsed, perr := inventory.ParseJSON(app.InventoryData)
		if perr != nil {
			out.Warnings = append(out.Warnings, "Stored inventory is invalid: "+perr.Error())
		} else {
			out.Groups = parsed.Groups
		}
		redactInventoryGroups(out.Groups)
		writeJSON(w, http.StatusOK, out)
		return
	}

	source := strings.TrimSpace(app.InventoryPath)
	var base repoInventory
	if source == "" {
		out.Warnings = append(out.Warnings, "This application has no inventory_path. Set it in the application configuration to preview hosts.")
	} else if s.repoCache == nil {
		out.Warnings = append(out.Warnings, "The hub repo snapshot cache is disabled, so the inventory cannot be read.")
	} else {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		base, err = s.readRepoInventory(r.Context(), app)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Enabled = base.enabled
		out.Commit = base.commit
		out.Warnings = append(out.Warnings, base.warnings...)
		out.Groups = base.groups
		out.Dynamic = base.dynamic
		out.DynamicFiles = base.dynamicFiles
	}

	if strings.TrimSpace(app.InventoryData) != "" {
		override, perr := inventory.ParseJSON(app.InventoryData)
		if perr != nil {
			out.Warnings = append(out.Warnings, "Stored override is invalid: "+perr.Error())
		} else {
			out.Groups = override.Groups
			out.Overridden = !sameInventoryGroups(base.groups, override.Groups)
			out.Dynamic = false
			out.DynamicFiles = nil
			out.Enabled = true
		}
	}
	redactInventoryGroups(out.Groups)
	writeJSON(w, http.StatusOK, out)
}

type repoInventory struct {
	groups       []inventory.Group
	commit       string
	dynamic      bool
	dynamicFiles []string
	warnings     []string
	enabled      bool
	loaded       bool
}

// readRepoInventory resolves the application's inventory path against the repo
// snapshot cache. Expected problems (missing path, unsupported revision, parse
// errors) are returned as warnings; only infrastructure failures are errors.
func (s *Server) readRepoInventory(ctx context.Context, app model.Application) (repoInventory, error) {
	var out repoInventory
	source := strings.TrimSpace(app.InventoryPath)
	if source == "" {
		out.warnings = append(out.warnings, "This application has no inventory_path. Set it in the application configuration to preview hosts.")
		return out, nil
	}
	if s.repoCache == nil {
		out.warnings = append(out.warnings, "The hub repo snapshot cache is disabled, so the inventory cannot be read.")
		return out, nil
	}
	out.enabled = true

	creds := gitops.Creds{}
	if repo, err := s.store.GetRepositoryByProjectURL(ctx, app.Project, app.RepoURL); err == nil {
		creds = gitops.Creds{
			Username:           repo.Username,
			Password:           repo.Password,
			SSHKey:             repo.SSHKey,
			InsecureSkipVerify: repo.InsecureSkipVerify,
		}
	}
	snap, err := s.repoCache.Ensure(ctx, app.RepoURL, app.Branch, creds, "")
	if err != nil {
		if errors.Is(err, repocache.ErrUnsupportedRevision) {
			out.warnings = append(out.warnings, "This revision is a semver range and cannot be previewed by the repo cache.")
			return out, nil
		}
		return out, err
	}
	files, err := repocache.ReadTree(snap, source)
	if err != nil {
		out.warnings = append(out.warnings, fmt.Sprintf("Cannot read %q: %v", source, err))
		return out, nil
	}
	if len(files) == 0 {
		out.warnings = append(out.warnings, fmt.Sprintf("No files found at %q in commit %s.", source, shortCommit(snap.Commit)))
		return out, nil
	}
	parsed := inventory.Parse(files)
	out.groups = parsed.Groups
	out.dynamic = parsed.Dynamic
	out.dynamicFiles = parsed.DynamicFiles
	out.warnings = append(out.warnings, parsed.Warnings...)
	out.commit = snap.Commit
	out.loaded = true
	return out, nil
}

func sameInventoryGroups(a, b []inventory.Group) bool {
	left, lerr := inventory.MarshalJSON(inventory.Result{Groups: a})
	right, rerr := inventory.MarshalJSON(inventory.Result{Groups: b})
	return lerr == nil && rerr == nil && left == right
}

// handleUpdateApplicationInventory stores the effective inventory for a hub or
// repo application. For repo sources the document becomes a Helios override.
// Values shown as redacted are restored from the stored override or the parsed
// repository inventory so editing a preview never overwrites a secret with the
// placeholder.
func (s *Server) handleUpdateApplicationInventory(w http.ResponseWriter, r *http.Request) {
	id, ok := appIDParam(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "missing app id")
		return
	}
	app, err := s.store.GetApplication(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "application not found")
			return
		}
		s.internalError(w, r, err)
		return
	}
	if !s.requireObject(w, r, "applications.update", app.Project) {
		return
	}
	owners, err := s.managedOwners(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	applyManaged(&app.ManagedBy, &app.ManagedByRepoID, owners, gitops.KindApplication, app.Name)
	if app.ManagedBy != "" {
		writeErr(w, http.StatusConflict, "application is managed by GitOps; edit the config repository instead")
		return
	}
	var in inventory.Result
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	in = inventory.Normalize(in)
	if err := inventory.Validate(in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	source := app.InventorySource
	if source == "" {
		source = model.InventorySourceRepo
	}
	var base repoInventory
	if source == model.InventorySourceRepo {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		base, err = s.readRepoInventory(r.Context(), app)
		if err != nil {
			s.log.Warn("failed to read repo inventory while saving override", "app", app.ID, "error", err)
		}
	}
	if old, perr := inventory.ParseJSON(app.InventoryData); perr == nil && strings.TrimSpace(app.InventoryData) != "" {
		restoreRedactedInventory(in, old)
	} else if base.loaded {
		restoreRedactedInventory(in, inventory.Result{Groups: base.groups})
	}
	data, err := inventory.MarshalJSON(in)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	overridden := false
	if source == model.InventorySourceRepo {
		overridden = !sameInventoryGroups(base.groups, in.Groups)
		// An override identical to the repository baseline carries no extra
		// information; keep the row clean so a later repo change is visible.
		if !overridden {
			data = ""
		}
	}
	if err := s.store.SetApplicationInventory(r.Context(), app.ID, source, data); err != nil {
		s.internalError(w, r, err)
		return
	}
	out := applicationInventory{
		Enabled:         source == model.InventorySourceHub || base.enabled,
		Source:          app.InventoryPath,
		InventorySource: source,
		Editable:        true,
		Overridden:      overridden,
		Commit:          base.commit,
		Groups:          in.Groups,
		Warnings:        []string{},
	}
	if source == model.InventorySourceRepo {
		out.Warnings = append(out.Warnings, base.warnings...)
	}
	redactInventoryGroups(out.Groups)
	writeJSON(w, http.StatusOK, out)
}

// handleResetApplicationInventory drops a Helios-managed inventory override.
// Repo-backed applications fall back to their repository inventory; hub-managed
// applications become empty until operators add groups again.
func (s *Server) handleResetApplicationInventory(w http.ResponseWriter, r *http.Request) {
	id, ok := appIDParam(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "missing app id")
		return
	}
	app, err := s.store.GetApplication(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "application not found")
			return
		}
		s.internalError(w, r, err)
		return
	}
	if !s.requireObject(w, r, "applications.update", app.Project) {
		return
	}
	owners, err := s.managedOwners(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	applyManaged(&app.ManagedBy, &app.ManagedByRepoID, owners, gitops.KindApplication, app.Name)
	if app.ManagedBy != "" {
		writeErr(w, http.StatusConflict, "application is managed by GitOps; edit the config repository instead")
		return
	}
	source := app.InventorySource
	if source == "" {
		source = model.InventorySourceRepo
	}
	if err := s.store.SetApplicationInventory(r.Context(), app.ID, source, ""); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func redactInventoryGroups(groups []inventory.Group) {
	for i := range groups {
		groups[i].Vars = redactInventoryVars(groups[i].Vars)
		for j := range groups[i].Hosts {
			groups[i].Hosts[j].Vars = redactInventoryVars(groups[i].Hosts[j].Vars)
		}
	}
}

func restoreRedactedInventory(next, old inventory.Result) {
	oldGroups := make(map[string]inventory.Group, len(old.Groups))
	for _, g := range old.Groups {
		oldGroups[g.Name] = g
	}
	for i := range next.Groups {
		g := &next.Groups[i]
		prev, ok := oldGroups[g.Name]
		if !ok {
			continue
		}
		restoreRedactedVars(g.Vars, prev.Vars)
		prevHosts := make(map[string]inventory.Host, len(prev.Hosts))
		for _, h := range prev.Hosts {
			prevHosts[h.Name] = h
		}
		for j := range g.Hosts {
			if ph, ok := prevHosts[g.Hosts[j].Name]; ok {
				restoreRedactedVars(g.Hosts[j].Vars, ph.Vars)
			}
		}
	}
}

func restoreRedactedVars(next, old map[string]any) {
	for key, value := range next {
		if text, ok := value.(string); ok && text == redactedValue {
			if prev, ok := old[key]; ok {
				next[key] = prev
			}
		}
	}
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func redactInventoryVars(vars map[string]any) map[string]any {
	if len(vars) == 0 {
		return vars
	}
	for key := range vars {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "password") || strings.Contains(lower, "passwd") ||
			strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
			vars[key] = redactedValue
		}
	}
	return vars
}
