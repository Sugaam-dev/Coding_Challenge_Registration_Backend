package services

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type AuditService struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
}

func NewAuditService(pool *pgxpool.Pool, logger *slog.Logger) *AuditService {
	return &AuditService{pool: pool, logger: logger}
}

func (s *AuditService) Log(ctx context.Context, actorType string, actorID *uuid.UUID, actorEmail, action, resourceType, resourceID string, details interface{}, ip, ua string) {
	detJSON, err := json.Marshal(details)
	if err != nil || string(detJSON) == "null" {
		detJSON = []byte("{}")
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO audit_logs (
			actor_type, actor_id, actor_email, action, resource_type, resource_id,
			details, ip_address, user_agent
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, actorType, actorID, actorEmail, action, resourceType, resourceID, string(detJSON), ip, ua)
	if err != nil {
		s.logger.Error("failed to persist audit log", "action", action, "error", err)
	}
}
