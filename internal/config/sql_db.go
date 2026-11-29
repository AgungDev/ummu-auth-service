package config

import (
	"fmt"
	"log/slog"
	"time"

	loggerpkg "auth_service/pkg/logger"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// ConnectDB opens a connection to the Postgres database with retry logic.
// This helps when the DB container is still starting while the service tries to connect.
func ConnectDB(dsn, serviceName, serviceVersion, environment string, structuredLogger *slog.Logger) (*gorm.DB, error) {
	gormLogger, err := loggerpkg.NewGormLoggerWithSlog(
		structuredLogger,
		serviceName,
		serviceVersion,
		environment,
		gormlogger.Info,
	)
	if err != nil {
		return nil, fmt.Errorf("initialize database logger: %w", err)
	}

	var db *gorm.DB

	maxAttempts := 10
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		db, err = gorm.Open(postgres.Open(dsn), &gorm.Config{
			Logger: gormLogger,
		})
		if err == nil {
			sqlDB, err2 := db.DB()
			if err2 == nil {
				if pingErr := sqlDB.Ping(); pingErr == nil {
					return db, nil
				} else {
					err = pingErr
				}
			} else {
				err = err2
			}
		}

		time.Sleep(time.Duration(attempt) * time.Second)
	}

	return nil, err
}

// GenerateDSN creates a PostgreSQL DSN from config
func GenerateDSN(cfg *Config) string {
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		cfg.DBConfig.Host,
		cfg.DBConfig.Port,
		cfg.DBConfig.User,
		cfg.DBConfig.Password,
		cfg.DBConfig.Name,
		cfg.DBConfig.SSLMode,
	)
}
