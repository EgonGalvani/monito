package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/egongalvani/monito/internal/store"
	sm "github.com/grafana/synthetic-monitoring-agent/pkg/pb/synthetic_monitoring"
)

type ctxKeyProbeID struct{}

// ProbeIDFromContext extracts the authenticated probe ID from the context.
func ProbeIDFromContext(ctx context.Context) (int64, bool) {
	val := ctx.Value(ctxKeyProbeID{})
	if val == nil {
		return 0, false
	}
	id, ok := val.(int64)
	return id, ok
}

// Server implements the Synthetic Monitoring gRPC APIs.
type Server struct {
	sm.UnimplementedChecksServer
	sm.UnimplementedTenantsServer

	store  *store.Store
	logger *log.Logger
}

// New constructs a Server backed by the provided store and logger.
func New(st *store.Store, logger *log.Logger) *Server {
	return &Server{store: st, logger: logger}
}

// Register registers the gRPC services on the provided server instance.
func (s *Server) Register(grpcServer *grpc.Server) {
	sm.RegisterChecksServer(grpcServer, s)
	sm.RegisterTenantsServer(grpcServer, s)
}

// RegisterProbe implements the Checks service and simply reports success if authentication succeeded.
func (s *Server) RegisterProbe(ctx context.Context, info *sm.ProbeInfo) (*sm.RegisterProbeResult, error) {
	probeID, ok := ProbeIDFromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "missing probe authentication")
	}

	probe, err := s.store.GetProbe(probeID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return &sm.RegisterProbeResult{
				Status: sm.Status{Code: sm.StatusCode_NOT_AUTHORIZED, Message: "probe not registered"},
			}, nil
		}
		return nil, status.Errorf(codes.Internal, "loading probe: %v", err)
	}

	probe.Version = info.Version
	probe.Commit = info.Commit
	probe.Buildstamp = info.Buildstamp

	return &sm.RegisterProbeResult{
		Probe:  *probe,
		Status: sm.Status{Code: sm.StatusCode_OK},
	}, nil
}

// GetChanges streams configuration updates to the probe.
func (s *Server) GetChanges(state *sm.ProbeState, stream sm.Checks_GetChangesServer) error {
	probeID, ok := ProbeIDFromContext(stream.Context())
	if !ok {
		return status.Error(codes.Unauthenticated, "missing probe authentication")
	}

	initial, err := s.initialChanges(probeID, state)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return status.Error(codes.NotFound, "probe not found")
		}
		return status.Errorf(codes.Internal, "building initial changes: %v", err)
	}

	if len(initial.Checks) > 0 || len(initial.Tenants) > 0 {
		if err := stream.Send(initial); err != nil {
			return err
		}
	}

	updates, cancel := s.store.Subscribe(probeID)
	defer cancel()

	for {
		select {
		case change, ok := <-updates:
			if !ok {
				return nil
			}
			
			msg := &sm.Changes{}

			// Append Checks, dereferencing each pointer
			if len(change.Checks) > 0 {
				for _, c := range change.Checks {
					msg.Checks = append(msg.Checks, *c)
				}
			}

			// Append Tenants, dereferencing each pointer
			if len(change.Tenants) > 0 {
				for _, t := range change.Tenants {
					msg.Tenants = append(msg.Tenants, *t)
				}
			}

			// Skip if both slices are empty
			if len(msg.Checks) == 0 && len(msg.Tenants) == 0 {
				continue
			}

			// Send the message
			if err := stream.Send(msg); err != nil {
				return err
			}

		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
}

func (s *Server) initialChanges(probeID int64, state *sm.ProbeState) (*sm.Changes, error) {
	checks, err := s.store.ListChecksForProbe(probeID)
	if err != nil {
		return nil, err
	}

	known := make(map[int64]float64, len(state.Checks))
	for _, ref := range state.Checks {
		known[ref.Id] = ref.LastModified
	}

	var changes sm.Changes
	changes.IsDeltaFirstBatch = len(state.Checks) > 0

	for _, check := range checks {
		op := sm.CheckOperation_CHECK_ADD
		if last, exists := known[check.Id]; exists {
			delete(known, check.Id)
			if !timestampsEqual(last, check.Modified) {
				op = sm.CheckOperation_CHECK_UPDATE
			} else {
				continue
			}
		}
		change := sm.CheckChange{Operation: op, Check: *check} // no pointer here
		changes.Checks = append(changes.Checks, change)        // append value
	}

	for id := range known {
		ch := sm.CheckChange{
			Operation: sm.CheckOperation_CHECK_DELETE,
			Check:     sm.Check{Id: id},
		}
		changes.Checks = append(changes.Checks, ch) // append value
	}

	probe, err := s.store.GetProbe(probeID)
	if err == nil {
		if tenant, err := s.store.GetTenant(probe.TenantId); err == nil {
			changes.Tenants = append(changes.Tenants, *tenant) // append value, not pointer
		}
	}


	return &changes, nil
}

// Ping echoes back the request sequence number.
func (s *Server) Ping(ctx context.Context, req *sm.PingRequest) (*sm.PongResponse, error) {
	if _, ok := ProbeIDFromContext(ctx); !ok {
		return nil, status.Error(codes.Unauthenticated, "missing probe authentication")
	}
	return &sm.PongResponse{Sequence: req.Sequence}, nil
}

// GetTenant implements the Tenants service.
func (s *Server) GetTenant(ctx context.Context, info *sm.TenantInfo) (*sm.Tenant, error) {
	if _, ok := ProbeIDFromContext(ctx); !ok {
		return nil, status.Error(codes.Unauthenticated, "missing probe authentication")
	}

	tenant, err := s.store.GetTenant(info.Id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, status.Error(codes.NotFound, "tenant not found")
		}
		return nil, status.Errorf(codes.Internal, "loading tenant: %v", err)
	}
	return tenant, nil
}

func timestampsEqual(a, b float64) bool {
	if a == 0 || b == 0 {
		return false
	}
	const epsilon = 1e-6
	return absFloat(a-b) < epsilon
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// AuthUnaryInterceptor authenticates unary RPCs.
func AuthUnaryInterceptor(st *store.Store, logger *log.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		ctx, err := authenticate(ctx, st, logger)
		if err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

// AuthStreamInterceptor authenticates streaming RPCs.
func AuthStreamInterceptor(st *store.Store, logger *log.Logger) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx, err := authenticate(ss.Context(), st, logger)
		if err != nil {
			return err
		}
		wrapped := &contextServerStream{ServerStream: ss, ctx: ctx}
		return handler(srv, wrapped)
	}
}

func authenticate(ctx context.Context, st *store.Store, logger *log.Logger) (context.Context, error) {
	if _, ok := ProbeIDFromContext(ctx); ok {
		return ctx, nil
	}

	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ctx, status.Error(codes.Unauthenticated, "missing metadata")
	}

	values := md.Get("authorization")
	if len(values) == 0 {
		return ctx, status.Error(codes.Unauthenticated, "missing authorization header")
	}

	token := parseBearer(values[0])
	if token == "" {
		return ctx, status.Error(codes.Unauthenticated, "invalid authorization header")
	}

	probeID, err := st.AuthenticateProbe(token)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ctx, status.Error(codes.PermissionDenied, "invalid token")
		}
		return ctx, status.Error(codes.Internal, fmt.Sprintf("authenticate probe: %v", err))
	}

	if logger != nil {
		logger.Printf("probe %d authenticated", probeID)
	}
	return context.WithValue(ctx, ctxKeyProbeID{}, probeID), nil
}

func parseBearer(value string) string {
	parts := strings.SplitN(value, " ", 2)
	if len(parts) == 2 {
		if strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
	}
	return strings.TrimSpace(value)
}

type contextServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (c *contextServerStream) Context() context.Context {
	return c.ctx
}

// NewGRPCServer creates a *grpc.Server configured with authentication interceptors.
func NewGRPCServer(st *store.Store, logger *log.Logger, opts ...grpc.ServerOption) *grpc.Server {
	chain := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(AuthUnaryInterceptor(st, logger)),
		grpc.ChainStreamInterceptor(AuthStreamInterceptor(st, logger)),
	}
	opts = append(chain, opts...)
	server := grpc.NewServer(opts...)
	New(st, logger).Register(server)
	return server
}
