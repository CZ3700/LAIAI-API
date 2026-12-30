package playground

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// DefaultQuotaBytes is the per-user Playground 2026 storage quota (100 MiB).
const DefaultQuotaBytes int64 = 100 * 1024 * 1024

// StorageStats summarizes a user's Playground 2026 object storage footprint.
type StorageStats struct {
	UsedBytes         int64 `json:"used_bytes"`
	QuotaBytes        int64 `json:"quota_bytes"`
	FileCount         int64 `json:"file_count"`
	StorageConfigured bool  `json:"storage_configured"`
}

// GetStorageStats returns the current user's active storage usage and effective quota.
func GetStorageStats(ctx context.Context, db *gorm.DB, orgID, userID uint64, storageConfigured bool) (StorageStats, error) {
	return GetStorageStatsWithDefault(ctx, db, orgID, userID, DefaultQuotaBytes, storageConfigured)
}

// GetStorageStatsWithDefault computes storage stats using defaultQuotaBytes when no SpaceGrant override exists.
func GetStorageStatsWithDefault(
	ctx context.Context,
	db *gorm.DB,
	orgID, userID uint64,
	defaultQuotaBytes int64,
	storageConfigured bool,
) (StorageStats, error) {
	if defaultQuotaBytes <= 0 {
		defaultQuotaBytes = DefaultQuotaBytes
	}
	stats := StorageStats{
		QuotaBytes:        defaultQuotaBytes,
		StorageConfigured: storageConfigured,
	}
	if db == nil || userID == 0 {
		return stats, nil
	}

	var grant SpaceGrant
	err := db.WithContext(ctx).Where("user_id = ?", userID).First(&grant).Error
	if err == nil && grant.QuotaBytes > 0 {
		stats.QuotaBytes = grant.QuotaBytes
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return stats, fmt.Errorf("load space grant: %w", err)
	}

	var agg struct {
		TotalBytes int64 `gorm:"column:total_bytes"`
		FileCount  int64 `gorm:"column:file_count"`
	}
	q := db.WithContext(ctx).Model(&Asset{}).
		Select("COALESCE(SUM(file_size), 0) AS total_bytes, COUNT(*) AS file_count").
		Where("user_id = ? AND is_deleted = 0", userID)
	if orgID > 0 {
		q = q.Where("org_id = ?", orgID)
	}
	if err := q.Scan(&agg).Error; err != nil {
		return stats, fmt.Errorf("sum asset storage: %w", err)
	}
	stats.UsedBytes = max(0, agg.TotalBytes)
	stats.FileCount = max(0, agg.FileCount)
	return stats, nil
}

// CheckQuota reports whether adding addBytes stays within the user's storage quota.
func CheckQuota(ctx context.Context, db *gorm.DB, orgID, userID uint64, addBytes int64) (StorageStats, bool, error) {
	return CheckQuotaWithDefault(ctx, db, orgID, userID, DefaultQuotaBytes, addBytes)
}

// CheckQuotaWithDefault checks quota using defaultQuotaBytes when no per-user SpaceGrant exists.
func CheckQuotaWithDefault(
	ctx context.Context,
	db *gorm.DB,
	orgID, userID uint64,
	defaultQuotaBytes, addBytes int64,
) (StorageStats, bool, error) {
	stats, err := GetStorageStatsWithDefault(ctx, db, orgID, userID, defaultQuotaBytes, true)
	if err != nil {
		return stats, false, err
	}
	if addBytes <= 0 {
		return stats, true, nil
	}
	return stats, addBytes <= stats.QuotaBytes-stats.UsedBytes, nil
}
