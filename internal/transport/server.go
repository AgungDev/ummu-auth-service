package transport

import (
	"auth_service/internal/config"
	"auth_service/internal/repositories"
	"auth_service/internal/security"
	"auth_service/internal/services"
	controllersAPI "auth_service/internal/transport/http"
	middleware_http "auth_service/internal/transport/http/middleware_http"
	"auth_service/internal/usecases"
	loggerpkg "auth_service/pkg/logger"
	seederpkg "auth_service/pkg/seeder"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

type Dependencies struct {
	Logger         loggerpkg.Logger
	SlogLogger     *slog.Logger
	HTTPMiddleware gin.HandlerFunc
}

type Server struct {
	engine          *gin.Engine
	host            string
	cfg             *config.Config
	logger          loggerpkg.Logger
	database        *sql.DB
	httpMiddleware  gin.HandlerFunc
	securityService security.SecurityService
	googleOIDC      services.GoogleOIDCService

	// Repositories
	userRepository       repositories.UserRepositoryInterface
	clientRepository     repositories.ClientRepositoryInterface
	roleRepository       repositories.RoleRepositoryInterface
	permissionRepository repositories.PermissionRepositoryInterface
	tokenRepository      repositories.TokenRepositoryInterface

	// Usecases
	userUsecase       usecases.UserUsecaseInterface
	clientUsecase     usecases.ClientUsecaseInterface
	roleUsecase       usecases.RoleUsecaseInterface
	permissionUsecase usecases.PermissionUsecaseInterface
	tokenUsecase      usecases.TokenUsecaseInterface
}

// NewServer initializes dependencies from config and returns a ready server.
func NewServer(cfg *config.Config, dependencies Dependencies) (*Server, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}
	if dependencies.Logger == nil {
		return nil, fmt.Errorf("application logger dependency is required")
	}
	if dependencies.SlogLogger == nil {
		return nil, fmt.Errorf("structured logger dependency is required")
	}
	if dependencies.HTTPMiddleware == nil {
		return nil, fmt.Errorf("HTTP telemetry middleware dependency is required")
	}

	// Connect to database
	dsn := config.GenerateDSN(cfg)
	db, err := config.ConnectDB(
		dsn,
		cfg.AppConfig.ServiceName,
		cfg.AppConfig.Version,
		cfg.AppConfig.Environment,
		dependencies.SlogLogger,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection pool: %w", err)
	}

	if cfg.AppConfig.Environment == "development" {
		if err := seederpkg.SeedDummyData(db); err != nil {
			if closeErr := sqlDB.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close database after seed failure: %w", closeErr))
			}
			return nil, fmt.Errorf("failed to seed development data: %w", err)
		}
	}

	// Initialize repositories
	userRepository := repositories.NewUserRepository(db)
	clientRepository := repositories.NewClientRepository(db)
	roleRepository := repositories.NewRoleRepository(db)
	permissionRepository := repositories.NewPermissionRepository(db)
	tokenRepository := repositories.NewTokenRepository(db)

	// Initialize shared services
	securityService := security.NewSecurityService(cfg.JWTConfig)
	logSvc := dependencies.Logger
	var googleOIDC services.GoogleOIDCService
	if cfg.GoogleOIDCConfig.ClientID != "" || cfg.GoogleOIDCConfig.ClientSecret != "" {
		googleOIDC, err = services.NewGoogleOIDCService(cfg.GoogleOIDCConfig)
		if err != nil {
			if closeErr := sqlDB.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close database after OIDC initialization failure: %w", closeErr))
			}
			return nil, fmt.Errorf("failed to initialize Google OIDC service: %w", err)
		}
	}

	// Initialize usecases
	userUsecase := usecases.NewUserUsecase(userRepository, securityService)
	clientUsecase := usecases.NewClientUsecase(clientRepository, securityService, logSvc)
	roleUsecase := usecases.NewRoleUsecase(roleRepository)
	permissionUsecase := usecases.NewPermissionUsecase(permissionRepository)
	tokenUsecase := usecases.NewTokenUsecase(tokenRepository)

	if cfg.AppConfig.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}
	gin.DefaultWriter = io.Discard
	gin.DefaultErrorWriter = io.Discard
	gin.DebugPrintRouteFunc = func(httpMethod, absolutePath, handlerName string, nuHandlers int) {}
	gin.DebugPrintFunc = func(format string, args ...interface{}) {}
	engine := gin.New()
	if err := engine.SetTrustedProxies(nil); err != nil {
		if closeErr := sqlDB.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close database after router initialization failure: %w", closeErr))
		}
		return nil, fmt.Errorf("failed to set trusted proxies: %w", err)
	}
	host := fmt.Sprintf(":%s", cfg.AppConfig.Port)

	return &Server{
		engine:               engine,
		host:                 host,
		cfg:                  cfg,
		logger:               logSvc,
		database:             sqlDB,
		httpMiddleware:       dependencies.HTTPMiddleware,
		securityService:      securityService,
		googleOIDC:           googleOIDC,
		userRepository:       userRepository,
		clientRepository:     clientRepository,
		roleRepository:       roleRepository,
		permissionRepository: permissionRepository,
		tokenRepository:      tokenRepository,
		userUsecase:          userUsecase,
		clientUsecase:        clientUsecase,
		roleUsecase:          roleUsecase,
		permissionUsecase:    permissionUsecase,
		tokenUsecase:         tokenUsecase,
	}, nil
}

// initRoutes initializes all routes and controllers
func (s *Server) initRoutes() {
	s.engine.Use(
		middleware_http.RequestLoggerMiddleware(s.logger),
		s.httpMiddleware,
		gin.Recovery(),
	)
	rg := s.engine.Group("/api/v1")

	healthCtrl := controllersAPI.NewHealthController(
		s.database,
		s.cfg.AppConfig.Name,
		s.cfg.AppConfig.Version,
		s.logger,
	)
	healthCtrl.Route(rg)

	// Authentication endpoints
	authUsecase := usecases.NewAuthUsecase(s.userUsecase, s.clientUsecase, s.roleUsecase, s.permissionUsecase, s.tokenUsecase, s.securityService, s.logger, s.cfg.JWTConfig.Issuer, 15, 24)
	authCtrl := controllersAPI.NewAuthController(
		authUsecase,
		s.securityService,
		s.googleOIDC,
		s.logger,
		s.cfg.AppConfig.Environment == "production",
		s.cfg.GoogleOIDCConfig.FrontendCallbackURL,
	)
	authCtrl.Route(rg)
	authCtrl.GoogleRoute(s.engine)

	// Protected resources
	protected := rg.Group("")
	protected.Use(middleware_http.AuthMiddleware(s.securityService, s.logger))
	protected.Use(middleware_http.RequireAudience("auth-service"))
	protected.Use(middleware_http.RequirePrincipalType("user"))
	userCtrl := controllersAPI.NewUserController(s.userUsecase, s.logger)
	userCtrl.Route(protected)

	roleCtrl := controllersAPI.NewRoleController(s.roleUsecase, s.logger)
	roleCtrl.Route(protected)

	permCtrl := controllersAPI.NewPermissionController(s.permissionUsecase, s.logger)
	permCtrl.Route(protected)

	clientCtrl := controllersAPI.NewClientController(s.clientUsecase, s.logger)
	clientCtrl.Route(protected)

	// OAuth endpoints remain open for token exchange
	tokenCtrlConfig := controllersAPI.TokenControllerConfig{
		Issuer:                s.cfg.JWTConfig.Issuer,
		AllowedAudiences:      s.cfg.JWTConfig.AllowedAudiences,
		AccessTokenTTLMinutes: 15,
	}
	tokenCtrl := controllersAPI.NewTokenController(
		s.clientUsecase,
		s.securityService,
		tokenCtrlConfig,
		s.logger,
	)
	tokenCtrl.Route(rg)
	s.engine.GET("/.well-known/jwks.json", tokenCtrl.JWKS)

	s.engine.NoRoute(func(ctx *gin.Context) {
		ctx.JSON(http.StatusNotFound, gin.H{"success": false, "message": "resource not found"})
	})
}

// Run starts the server and shuts it down when the context is cancelled.
func (s *Server) Run(ctx context.Context) error {
	s.initRoutes()
	s.logger.Info("", "", "", "service started", slog.String("port", s.cfg.AppConfig.Port))

	server := &http.Server{
		Addr:              s.host,
		Handler:           s.engine,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("server failed to run on %s: %w", s.host, err)
		}
		return nil
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			return fmt.Errorf("gracefully shut down server: %w", err)
		}
		return nil
	}
}

func (s *Server) Close() error {
	if s.database == nil {
		return nil
	}
	return s.database.Close()
}
