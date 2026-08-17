package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // embed IANA tzdata so scratch image honours TZ

	"github.com/hualong/patrol/internal/api"
	"github.com/hualong/patrol/internal/app"
	"github.com/hualong/patrol/internal/background"
	"github.com/hualong/patrol/internal/domain"
	"github.com/hualong/patrol/internal/store"
)

const (
	defaultPort = "47409"
)

func main() {
	port := os.Getenv("PATROL_PORT")
	if port == "" {
		port = defaultPort
	}
	dataPath := os.Getenv("PATROL_DATA_PATH")
	if dataPath == "" {
		dataPath = "data/state.json"
	}

	st, err := store.New(dataPath)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	svc := app.New(st)
	seed(svc)

	worker := background.New(svc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go worker.RunSLAMonitor(ctx, 30*time.Second)
	go worker.RunMissedPatrolChecker(ctx, 30*time.Second)

	mux := api.NewRouter(svc)
	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		log.Printf("祁连山华隆保护站巡护调度平台 listening on :%s", port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down...")
	cancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}

// seed registers a small set of vehicles and materials when the store is empty,
// so a fresh deployment is immediately usable without manual configuration.
func seed(svc *app.Service) {
	if len(svc.Vehicles()) == 0 {
		for _, v := range []string{"V-1001", "V-1002", "V-1003"} {
			svc.RegisterVehicle(v)
		}
	}
	if len(svc.Materials()) == 0 {
		items := []struct{ id, name string }{
			{"M-RADIO-01", "对讲机"},
			{"M-RADIO-02", "对讲机"},
			{"M-FIRST-AID-01", "急救包"},
		}
		for _, it := range items {
			_ = svc.AddMaterial(&domain.Material{ID: it.id, Name: it.name})
		}
	}
}
