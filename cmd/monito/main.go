package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"github.com/egongalvani/monito/internal/grpcserver"
	"github.com/egongalvani/monito/internal/httpapi"
	"github.com/egongalvani/monito/internal/store"
)

func main() {
	var (
		grpcListen = flag.String("grpc-listen", ":4031", "gRPC listen address")
		httpListen = flag.String("http-listen", ":8080", "HTTP admin listen address")
		dataFile   = flag.String("data", "", "Path to JSON configuration file")
	)

	flag.Parse()

	logger := log.New(os.Stdout, "synthetic-monitoring-api ", log.LstdFlags|log.Lmicroseconds)

	st := store.New()
	if *dataFile != "" {
		if err := st.Load(*dataFile); err != nil {
			logger.Fatalf("failed to load data file %q: %v", *dataFile, err)
		}
		logger.Printf("loaded configuration from %s", *dataFile)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	grpcListener, err := net.Listen("tcp", *grpcListen)
	if err != nil {
		logger.Fatalf("failed to listen on %s: %v", *grpcListen, err)
	}

	grpcServer := grpcserver.NewGRPCServer(st, logger)

	httpSrv := &http.Server{
		Addr:              *httpListen,
		Handler:           httpapi.New(st, logger).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 2)

	go func() {
		logger.Printf("gRPC listening on %s", *grpcListen)
		if err := grpcServer.Serve(grpcListener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			errCh <- fmt.Errorf("grpc server: %w", err)
		}
	}()

	go func() {
		logger.Printf("HTTP listening on %s", *httpListen)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http server: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
		logger.Printf("shutdown requested: %v", ctx.Err())
	case err := <-errCh:
		if err != nil {
			logger.Printf("server error: %v", err)
		}
	}

	stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	grpcServer.GracefulStop()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Printf("http shutdown error: %v", err)
	}

	// Drain outstanding errors
	close(errCh)
	for err := range errCh {
		if err != nil {
			logger.Printf("server error: %v", err)
		}
	}

	logger.Printf("shutdown complete")
}
