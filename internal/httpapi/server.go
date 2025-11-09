package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/egongalvani/monito/internal/store"
	sm "github.com/grafana/synthetic-monitoring-agent/pkg/pb/synthetic_monitoring"
)

// Server exposes a minimal REST API to manage store entities.
type Server struct {
	store  *store.Store
	logger *log.Logger
}

// New constructs a Server.
func New(st *store.Store, logger *log.Logger) *Server {
	return &Server{store: st, logger: logger}
}

// Handler returns an http.Handler implementing all routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/api/v1/tenants", s.handleTenants)
	mux.HandleFunc("/api/v1/tenants/", s.handleTenant)
	mux.HandleFunc("/api/v1/probes", s.handleProbes)
	mux.HandleFunc("/api/v1/probes/", s.handleProbe)
	mux.HandleFunc("/api/v1/checks", s.handleChecks)
	mux.HandleFunc("/api/v1/checks/", s.handleCheck)
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleTenants(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.store.ListTenants())
	case http.MethodPost:
		var tenant sm.Tenant
		if !decodeJSON(w, r, &tenant) {
			return
		}
		if err := s.store.UpsertTenant(r.Context(), &tenant); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, tenant)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleTenant(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/v1/tenants/"))
	if !ok {
		writeError(w, http.StatusBadRequest, errInvalidID)
		return
	}

	switch r.Method {
	case http.MethodGet:
		tenant, err := s.store.GetTenant(id)
		if err != nil {
			writeError(w, statusFromError(err), err)
			return
		}
		writeJSON(w, tenant)
	case http.MethodPut:
		var tenant sm.Tenant
		if !decodeJSON(w, r, &tenant) {
			return
		}
		tenant.Id = id
		if err := s.store.UpsertTenant(r.Context(), &tenant); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, tenant)
	case http.MethodDelete:
		if err := s.store.DeleteTenant(r.Context(), id); err != nil {
			writeError(w, statusFromError(err), err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		methodNotAllowed(w)
	}
}

type probePayload struct {
	Token string `json:"token"`
	*sm.Probe
}

func (s *Server) handleProbes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.store.ListProbes())
	case http.MethodPost:
		var payload probePayload
		if !decodeJSON(w, r, &payload) {
			return
		}
		if payload.Probe == nil {
			writeError(w, http.StatusBadRequest, errMissingPayload)
			return
		}
		if err := s.store.UpsertProbe(r.Context(), payload.Probe, payload.Token); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, payload.Probe)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleProbe(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/v1/probes/"))
	if !ok {
		writeError(w, http.StatusBadRequest, errInvalidID)
		return
	}

	switch r.Method {
	case http.MethodGet:
		probe, err := s.store.GetProbe(id)
		if err != nil {
			writeError(w, statusFromError(err), err)
			return
		}
		writeJSON(w, probe)
	case http.MethodPut:
		var payload probePayload
		if !decodeJSON(w, r, &payload) {
			return
		}
		if payload.Probe == nil {
			writeError(w, http.StatusBadRequest, errMissingPayload)
			return
		}
		payload.Probe.Id = id
		if err := s.store.UpsertProbe(r.Context(), payload.Probe, payload.Token); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, payload.Probe)
	case http.MethodDelete:
		if err := s.store.DeleteProbe(r.Context(), id); err != nil {
			writeError(w, statusFromError(err), err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleChecks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.store.ListChecks())
	case http.MethodPost:
		var check sm.Check
		if !decodeJSON(w, r, &check) {
			return
		}
		if err := s.store.UpsertCheck(r.Context(), &check); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, check)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/v1/checks/"))
	if !ok {
		writeError(w, http.StatusBadRequest, errInvalidID)
		return
	}

	switch r.Method {
	case http.MethodPut:
		var check sm.Check
		if !decodeJSON(w, r, &check) {
			return
		}
		check.Id = id
		if err := s.store.UpsertCheck(r.Context(), &check); err != nil {
			writeError(w, statusFromError(err), err)
			return
		}
		writeJSON(w, check)
	case http.MethodDelete:
		if err := s.store.DeleteCheck(r.Context(), id); err != nil {
			writeError(w, statusFromError(err), err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		checks := s.store.ListChecks()
		for _, check := range checks {
			if check.Id == id {
				writeJSON(w, check)
				return
			}
		}
		writeError(w, http.StatusNotFound, store.ErrNotFound)
	default:
		methodNotAllowed(w)
	}
}

var (
	errInvalidID      = errors.New("invalid identifier")
	errMissingPayload = errors.New("missing payload")
)

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func methodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Allow", "GET,POST,PUT,DELETE")
	w.WriteHeader(http.StatusMethodNotAllowed)
}

func parseID(segment string) (int64, bool) {
	if segment == "" {
		return 0, false
	}
	if idx := strings.Index(segment, "/"); idx >= 0 {
		segment = segment[:idx]
	}
	id, err := strconv.ParseInt(segment, 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}

func statusFromError(err error) int {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}
