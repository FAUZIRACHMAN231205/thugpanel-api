// cmd/api: HTTP API ThugPanel. Satu-satunya komponen yang mengakses MySQL.
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/admin"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/billing"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/checkout"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/client"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/config"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/database"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/handler"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/hostingdb"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	mw "github.com/FAUZIRACHMAN231205/thugpanel-api/internal/middleware"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/midtrans"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/payment"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/provision"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/secretbox"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	db, err := database.Connect(cfg.DSN())
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()
	log.Printf("terhubung ke MySQL %s:%s/%s", cfg.DBHost, cfg.DBPort, cfg.DBName)

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// middleware.RealIP sengaja tidak dipakai: header X-Forwarded-For bisa
	// dipalsukan untuk mengakali rate limit login (lihat httpx.ClientIP).
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	// CORS: hanya origin frontend yang terdaftar di .env, bukan "*".
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.CORSOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", auth.CSRFHeader, "X-Local-Dev-Role"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	health := &handler.HealthHandler{DB: db}
	r.Get("/health", health.Health)

	users := &repository.UserRepository{DB: db}
	tokens := &auth.TokenService{Secret: cfg.JWTSecret, AccessTTL: cfg.AccessTTL}
	authMW := &mw.Auth{Tokens: tokens, Users: users, AllowLocalRoleSwitch: cfg.AllowLocalRoleSwitch}

	products := &handler.ProductHandler{Repo: &repository.ProductRepository{DB: db}}
	authH := &handler.AuthHandler{
		DB:       db,
		Users:    users,
		Sessions: &repository.SessionRepository{DB: db},
		Attempts: &repository.LoginAttemptRepository{DB: db},
		Tokens:   tokens,
		Cookies:  auth.Cookies{Secure: cfg.CookieSecure, AccessTTL: cfg.AccessTTL, RefreshTTL: cfg.RefreshTTL},
	}

	mt := midtrans.NewClient(cfg.MidtransServerKey, cfg.MidtransSigningKey, cfg.MidtransProduction, cfg.MidtransSnapURL, cfg.MidtransAPIURL)
	if !mt.Configured() {
		log.Println("PERINGATAN: MIDTRANS_SERVER_KEY kosong, pembayaran tidak aktif")
	}
	if cfg.MidtransSigningKey == "" {
		log.Println("PERINGATAN: MIDTRANS_SIGNATURE_KEY kosong, semua webhook Midtrans akan ditolak")
	}
	payments := &payment.Service{DB: db, Midtrans: mt, ExpiryGrace: 15 * time.Minute,
		RenewalPayDays: cfg.SuspendAfterDays + cfg.TerminateAfterDays}
	paymentH := &handler.PaymentHandler{Service: payments}

	box, err := secretbox.New(cfg.EncryptionKey)
	if err != nil {
		log.Fatalf("APP_ENCRYPTION_KEY: %v", err)
	}
	var agents agent.Provider = agent.MockProvider{}
	if cfg.AgentMode == "http" {
		agents = &agent.DBProvider{DB: db, Box: box, HTTP: &http.Client{}}
		log.Println("agent: mode http (endpoint & secret dari tabel servers)")
	} else {
		log.Println("PERINGATAN: AGENT_MODE=mock, VPS/hosting tidak dibuat sungguhan")
	}
	products.Agents = agents
	checkoutH := &handler.CheckoutHandler{
		Service:  &checkout.Service{DB: db, BaseDomain: cfg.BaseDomain, InvoiceTTL: cfg.InvoiceTTL, Agents: agents},
		Payments: payments,
	}

	clientSvc := &client.Service{DB: db, Agents: agents, Box: box}
	if cfg.HostingDBDSN != "" {
		hdb, err := database.Connect(cfg.HostingDBDSN)
		if err != nil {
			log.Fatalf("hosting db: %v", err)
		}
		defer hdb.Close()
		clientSvc.Databases = &hostingdb.Provisioner{DB: hdb, Host: cfg.HostingDBHost}
	} else {
		log.Println("PERINGATAN: HOSTING_DB_DSN kosong, fitur buat/hapus database pelanggan nonaktif")
	}
	clientH := &handler.ClientHandler{Service: clientSvc}
	adminH := &handler.AdminHandler{Service: &admin.Service{DB: db}, Agents: agents}

	// Pekerjaan latar: batalkan invoice yang lewat jatuh tempo tiap menit.
	bgCtx, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	go payments.RunExpiryLoop(bgCtx, time.Minute)
	// Buat VPS / akun hosting untuk layanan yang sudah dibayar.
	worker := &provision.Worker{DB: db, Agents: agents, Box: box,
		IPPool: cfg.VPSIPPool, SSHPortMin: cfg.SSHPortMin, SSHPortMax: cfg.SSHPortMax}
	go worker.Run(bgCtx, cfg.ProvisionInterval)
	// Tagihan bulanan: invoice perpanjangan, overdue, suspend, terminate, unsuspend.
	billingW := &billing.Worker{DB: db, Agents: agents,
		RenewDaysBefore: cfg.RenewDaysBefore, SuspendAfterDays: cfg.SuspendAfterDays,
		TerminateAfterDays: cfg.TerminateAfterDays}
	if clientSvc.Databases != nil {
		billingW.Databases = clientSvc.Databases
	}
	go billingW.Run(bgCtx, cfg.BillingInterval)

	r.Route("/api", func(r chi.Router) {
		r.Use(mw.CSRF)

		// Publik
		r.Get("/products", products.List)
		r.Post("/checkout", checkoutH.Checkout)
		r.Post("/invoices/{invoice_number}/pay", paymentH.Pay)
		r.Get("/invoices/{invoice_number}/status", paymentH.Status)
		r.Post("/webhooks/midtrans", paymentH.MidtransWebhook)
		r.Post("/auth/login", authH.Login)
		r.Post("/auth/refresh", authH.Refresh)
		r.Post("/auth/logout", authH.Logout)

		// Wajib login
		r.Group(func(r chi.Router) {
			r.Use(authMW.Authenticate)
			r.Get("/me", authH.Me)

			// Client (semua query difilter user_id dari token)
			r.Get("/services", clientH.ListServices)
			r.Get("/services/{id}", clientH.GetService)
			r.Put("/services/{id}/php-version", clientH.SetPHPVersion)
			r.Get("/services/{id}/databases", clientH.ListDatabases)
			r.Post("/services/{id}/databases", clientH.CreateDatabase)
			r.Delete("/services/{id}/databases/{dbId}", clientH.DeleteDatabase)
			r.Get("/services/{id}/domains", clientH.ListDomains)
			r.Post("/services/{id}/domains", clientH.CreateDomain)
			r.Post("/services/{id}/domains/{domainId}/verify", clientH.VerifyDomain)
			r.Delete("/services/{id}/domains/{domainId}", clientH.DeleteDomain)
			r.Post("/services/{id}/power", clientH.Power)
			r.Get("/services/{id}/vps/root-password", clientH.RootPassword)
			r.Get("/invoices", clientH.ListInvoices)

			// Khusus admin
			r.Route("/admin", func(r chi.Router) {
				r.Use(mw.RequireRole("admin"))
				r.Get("/overview", adminH.Overview)
				r.Get("/users", adminH.ListUsers)
				r.Get("/users/{id}/services", adminH.ListClientServices)
				r.Patch("/users/{id}/status", adminH.SetUserStatus)
				r.Post("/services/{id}/terminate", adminH.TerminateService)
				r.Post("/services/{id}/provisioning-retry", adminH.RetryProvisioning)
				r.Get("/servers", adminH.ListServers)
				r.Get("/products", adminH.ListProducts)
				r.Put("/products/{id}", adminH.UpdateProduct)
				r.Get("/invoices", adminH.ListInvoices)
				r.Get("/logs", adminH.Logs)
			})
		})
	})

	// Rute yang tidak ada / method salah tetap pakai format respons seragam.
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, http.StatusNotFound, "NOT_FOUND", "Endpoint tidak ditemukan")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method tidak diizinkan")
	})

	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.AppHost, cfg.AppPort),
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("API jalan di http://%s", net.JoinHostPort(cfg.AppHost, cfg.AppPort))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()

	// Graceful shutdown saat Ctrl+C.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Println("mematikan server...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
