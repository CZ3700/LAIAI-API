-- 0007_invocations_zero_err_idx_pg.sql: partial indexes for status_code = 0 error cleanup on hot and archive tables

CREATE INDEX IF NOT EXISTS idx_invocations_zero_err_cleanup
    ON invocations (created_at, id) WHERE status_code = 0 AND status <> 'success';
CREATE INDEX IF NOT EXISTS idx_inv_archive_zero_err_cleanup
    ON invocations_archive (created_at, id) WHERE status_code = 0 AND status <> 'success';
