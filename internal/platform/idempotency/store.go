// Package idempotency owns the shared v2 write-key namespace and replay window.
package idempotency

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/jobs"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TTL is measured from acceptance, never from the start of processing.
const TTL = 24 * time.Hour

// ScopedKey prevents collisions between users, clusters and legacy raw keys.
func ScopedKey(cluster, actor, key string) (string, string) {
	scope := fmt.Sprintf("v2:%q:%q", cluster, actor)
	return scope, fmt.Sprintf("v2:%x", sha256.Sum256([]byte(scope+":"+key)))
}

// CleanupExpired never evicts in-flight requests or their still-active jobs.
func CleanupExpired(db *gorm.DB) error {
	active := db.Model(&model.OperationJob{}).Select("id").
		Where("status IN ?", []string{jobs.StatusPending, jobs.StatusRunning, jobs.StatusCancelling})
	return db.Unscoped().Where("expires_at <= ? AND status <> 0", time.Now()).
		Where("job_id IS NULL OR job_id = 0 OR job_id NOT IN (?)", active).
		Delete(&model.IdempotencyRecord{}).Error
}

// Reserve atomically claims a key before any side effects. A non-nil result is
// the previous owner's record, which can be either pending or replayable.
func Reserve(db *gorm.DB, record *model.IdempotencyRecord) (*model.IdempotencyRecord, error) {
	var previous *model.IdempotencyRecord
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := CleanupExpired(tx); err != nil {
			return err
		}
		result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).Create(record)
		if result.Error != nil || result.RowsAffected == 1 {
			return result.Error
		}
		previous = &model.IdempotencyRecord{}
		return tx.Where("key = ?", record.Key).First(previous).Error
	})
	return previous, err
}

// Complete records the accepted response even when the original HTTP client
// has disconnected. A failed save leaves the claim in place, preventing reruns.
func Complete(db *gorm.DB, id uint, status int, contentType, body string, jobID uint) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	claim := db.WithContext(ctx).Model(&model.IdempotencyRecord{}).Where("id = ?", id)
	if jobID != 0 && status >= 400 {
		// Scheduling can fail after the pending job was committed.
		claim = claim.Where("status = 0 OR (status = 202 AND job_id = ?)", jobID)
	} else {
		claim = claim.Where("status = 0")
	}
	res := claim.Updates(map[string]any{"status": status, "content_type": contentType, "response_body": body,
		"job_id": jobID, "expires_at": time.Now().Add(TTL)})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("idempotency claim %d is not pending", id)
	}
	return nil
}
