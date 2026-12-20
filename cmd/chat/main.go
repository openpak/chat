// Chat: the neutral message store (universal-social-prd §4d). One Postgres
// table of {from, to, kind, body, sent_at}; the core's friendship answer at
// the door; every send announced on the core's universal event stream so each
// family's adapter delivers it in its own transport. Ports: 20130 HTTP,
// 20131 gRPC, 20132 metrics (ports.md, block 20130).
package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"google.golang.org/grpc"

	api "openpak/chat/internal/api"
	"openpak/chat/internal/core"
	"openpak/chat/internal/grpcapi"
	"openpak/chat/internal/grpclog"
	"openpak/chat/internal/httplog"
	"openpak/chat/internal/service"
	"openpak/chat/internal/store"
	chatv1 "openpak/chat/proto/openpak/chat/v1"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pakkaURL, pakkaKey := os.Getenv("CHAT_PAKKA_URL"), os.Getenv("CHAT_PAKKA_KEY")
	pool, err := store.Open(ctx, env("CHAT_DATABASE_URL", "postgres://postgres:test@127.0.0.1:54329/chat?sslmode=disable"), pakkaURL != "" && pakkaKey != "")
	if err != nil {
		log.Fatalf("chat: database: %v", err)
	}
	defer closeStore(pool.Close)

	coreClient, err := core.Dial(env("CHAT_CORE_ADDRESS", "127.0.0.1:20001"), os.Getenv("CHAT_CORE_INTERNAL_KEY"))
	if err != nil {
		log.Fatalf("chat: %v", err)
	}

	svc := &service.Service{Store: pool, Core: coreClient}
	if raw := os.Getenv("CHAT_WARNING_START"); raw != "" {
		start, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			log.Fatal("invalid CHAT_WARNING_START")
		}
		svc.WarningStart = start
	}
	svc.CommunityPaused = os.Getenv("CHAT_COMMUNITY_PAUSED") == "1"

	if pakkaURL != "" && pakkaKey != "" {
		go svc.Monitor(ctx, pakkaURL, pakkaKey)
		go svc.Schedule.Refresh(ctx, os.Getenv("CHAT_MK8_URL"), os.Getenv("CHAT_MK8D_URL"), os.Getenv("CHAT_SPLAT3_URL"), pakkaURL, pakkaKey)
	}
	if n, err := strconv.Atoi(os.Getenv("CHAT_TITLE_RATE_PER_MIN")); err == nil && n > 0 {
		svc.TitleRatePerMinute = n
	}
	// Expired title messages are already invisible; this deletes them.
	go svc.CollectTitleGarbage(ctx, 10*time.Minute, pakkaURL != "" && pakkaKey != "")
	internalKey := os.Getenv("CHAT_INTERNAL_KEY")

	// HTTP: the website's surface.
	mux := http.NewServeMux()
	(&api.Server{
		PublishKey:       os.Getenv("CHAT_COMMUNITY_PUBLISH_KEY"),
		PakkaAccountID:   os.Getenv("CHAT_PAKKA_ACCOUNT_ID"),
		Svc:              svc,
		Key:              internalKey,
		CommunityEnabled: pakkaURL != "" && pakkaKey != "",
	}).Register(mux)
	httpAddr := env("CHAT_HTTP_ADDR", "127.0.0.1:20130")
	httpSrv := &http.Server{Addr: httpAddr, Handler: httplog.Middleware(mux)}
	grpcAddr := env("CHAT_GRPC_ADDR", "127.0.0.1:20131")
	lis, err := net.Listen("tcp", grpcAddr)
	if err != nil {
		log.Fatalf("chat: grpc listen: %v", err)
	}
	gs := grpc.NewServer(grpc.ChainUnaryInterceptor(grpclog.Unary))
	chatv1.RegisterChatServer(gs, grpcapi.New(svc, internalKey))
	// Metrics: this deployment has none beyond the process itself yet; keep
	// the port claimed so the block stays 20130..20139.
	metricsAddr := env("CHAT_METRICS_ADDR", "127.0.0.1:20132")
	m := http.NewServeMux()
	m.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	metrics := &http.Server{Addr: metricsAddr, Handler: m, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("listening: http=%s grpc=%s metrics=%s", httpAddr, grpcAddr, metricsAddr)
	errs := make(chan error, 3)
	go func() { errs <- httpSrv.ListenAndServe() }()
	go func() { errs <- gs.Serve(lis) }()
	go func() { errs <- metrics.ListenAndServe() }()
	select {
	case err := <-errs:
		log.Fatalf("listener stopped: %v", err)
	case <-ctx.Done():
	}
	stop()
	drain(6*time.Second, gs, httpSrv, metrics)
}
