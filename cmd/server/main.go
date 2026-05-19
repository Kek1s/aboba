package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/quizgen/quizgen/internal/config"
	"github.com/quizgen/quizgen/internal/db"
	"github.com/quizgen/quizgen/internal/handlers"
	"github.com/quizgen/quizgen/internal/middleware"
	"github.com/quizgen/quizgen/internal/repository"
	"github.com/quizgen/quizgen/internal/service"
)

func main() {
	// ── Config ────────────────────────────────────────────────────────────────
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	if cfg.App.Env == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	// ── Database ──────────────────────────────────────────────────────────────
	database, err := db.Connect(cfg.DB)
	if err != nil {
		log.Fatalf("db connect: %v", err)
	}
	defer database.Close()

	if err := db.Migrate(database); err != nil {
		log.Fatalf("migrations: %v", err)
	}

	// ── Repositories ──────────────────────────────────────────────────────────
	userRepo := repository.NewUserRepository(database)
	quizRepo := repository.NewQuizRepository(database)

	// ── Services ──────────────────────────────────────────────────────────────
	llmSvc := service.NewLLMService(cfg.LLM)
	authSvc := service.NewAuthService(userRepo, cfg.App.SecretKey, cfg.Session.TTL)
	quizSvc := service.NewQuizService(quizRepo, llmSvc, cfg)

	// ── Handlers ──────────────────────────────────────────────────────────────
	authHandler := handlers.NewAuthHandler(authSvc)
	quizHandler := handlers.NewQuizHandler(quizSvc, quizRepo, cfg)

	// ── Router ────────────────────────────────────────────────────────────────
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	// Static files & SPA
	r.Static("/static", "./static")

	r.GET("/", func(c *gin.Context) {
		c.File("./static/index.html")
	})

	r.GET("/play/:token", func(c *gin.Context) {
		c.File("./static/index.html")
	})

	// Health check
	r.GET("/health", func(c *gin.Context) {
		if err := database.PingContext(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unhealthy", "db": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// ── API routes ────────────────────────────────────────────────────────────
	api := r.Group("/api")

	// Auth (public)
	auth := api.Group("/auth")
	{
		auth.POST("/register", authHandler.Register)
		auth.POST("/login", authHandler.Login)
	}

	// Public quiz play (student, no auth needed)
	api.GET("/sessions/:token", quizHandler.GetSession)
	api.POST("/sessions/:token/answers", quizHandler.SubmitAnswer)
	api.POST("/sessions/:token/finish", quizHandler.FinishSession)

	// Protected (teacher)
	protected := api.Group("/")
	protected.Use(middleware.Auth(authSvc))
	{
		// Quiz CRUD
		protected.GET("/quizzes", quizHandler.List)
		protected.GET("/quizzes/:id", quizHandler.Get)
		protected.PUT("/quizzes/:id", quizHandler.Update)
		protected.DELETE("/quizzes/:id", quizHandler.Delete)
		protected.POST("/quizzes/:id/publish", quizHandler.Publish)
		protected.GET("/quizzes/:id/stats", quizHandler.Stats)

		// Session (personal link) creation — teacher only
		protected.POST("/quizzes/:id/sessions", quizHandler.CreateSession)

		// Generate (rate-limited)
		genGroup := protected.Group("/quizzes")
		genGroup.Use(middleware.RateLimit(userRepo, cfg.RateLimit))
		genGroup.POST("/generate", quizHandler.Generate)
	}

	// ── Server ────────────────────────────────────────────────────────────────
	srv := &http.Server{
		Addr:         ":" + cfg.App.Port,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 120 * time.Second, // generous for LLM calls
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		log.Printf("🚀 QuizGen listening on :%s (env=%s)", cfg.App.Port, cfg.App.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down gracefully…")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("forced shutdown: %v", err)
	}
	log.Println("Server stopped.")
}
