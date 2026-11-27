package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/Bert-Oja/whatsapp-mcp/internal/auth"
	"github.com/Bert-Oja/whatsapp-mcp/internal/tenant"
)

func runMulti(cfg config) int {
	logger := waLog.Stdout("Main", cfg.logLevel, true)

	if err := os.MkdirAll(cfg.storeDir, 0o700); err != nil {
		logger.Errorf("create store directory: %v", err)
		return 1
	}
	store, err := auth.OpenStore(cfg.storeDir)
	if err != nil {
		logger.Errorf("%v", err)
		return 1
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	publicURL := strings.TrimRight(cfg.publicURL, "/")
	mediaBase := cfg.mediaBase
	if mediaBase == "" {
		mediaBase = publicURL + "/media"
	}

	manager := tenant.NewManager(ctx, tenant.Options{
		Root:         cfg.storeDir,
		Store:        store,
		Logger:       logger,
		AllowWrites:  cfg.allowWrite,
		MediaBaseURL: mediaBase,
		PairURL:      publicURL + "/pair",
	})

	authServer, err := auth.NewServer(auth.Config{
		PublicURL: publicURL,
		Store:     store,
		Pairer:    manager,
		Logf:      logger.Infof,
	})
	if err != nil {
		logger.Errorf("%v", err)
		return 1
	}

	if cfg.allowWrite {
		logger.Warnf("Writes are ENABLED for every tenant: the send tools are exposed")
	}

	prefix := authServer.Prefix()
	mux := http.NewServeMux()
	authServer.Register(mux)
	mux.Handle(prefix, authServer.RequireToken(mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return manager.Server(auth.TenantFromContext(r.Context()))
	}, nil)))
	mux.Handle("GET "+prefix+"/media/{account}/{chat}/{file}", authServer.RequireToken(mediaHandler(manager)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		connected, total := manager.Connected()
		fmt.Fprintf(w, "ok %d/%d connected\n", connected, total)
	})

	go manager.Run()
	go authServer.Sweep(ctx)

	httpServer := &http.Server{Addr: cfg.httpAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		logger.Infof("Multi-tenant MCP server listening on %s, public URL %s", cfg.httpAddr, publicURL)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Errorf("HTTP server error: %v", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	time.Sleep(500 * time.Millisecond)
	return 0
}

func mediaHandler(m *tenant.Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dir, ok := m.StoreDir(auth.TenantFromContext(r.Context()), r.PathValue("account"))
		chat, file := r.PathValue("chat"), r.PathValue("file")
		if !ok || !safeSegment(chat) || !safeSegment(file) || strings.HasPrefix(file, "whatsapp.db") || strings.HasPrefix(file, "messages.db") {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(filepath.Join(dir, chat, file))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-store")
		http.ServeContent(w, r, file, info.ModTime(), f)
	})
}

func safeSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}
