-- 001_init: file metadata (implementation plan §4.1).

CREATE TABLE files (
    id            TEXT PRIMARY KEY,                 -- file_<26 base32>
    company_id    TEXT NOT NULL,
    kind          TEXT NOT NULL CHECK (kind IN ('brief', 'asset', 'package', 'logo')),
    status        TEXT NOT NULL CHECK (status IN ('PENDING', 'AVAILABLE', 'DELETING', 'DELETED')),
    object_key    TEXT NOT NULL UNIQUE,             -- companies/{companyId}/{kind}/{id}
    content_type  TEXT NOT NULL,
    size_bytes    INTEGER NOT NULL,                 -- declared, then actual
    sha256        TEXT,                             -- hex, set when AVAILABLE
    filename      TEXT,                             -- sanitised original name, display only
    campaign_id   TEXT,
    task_id       TEXT,
    run           INTEGER,
    uploaded_by   TEXT,                             -- userId (public upload) or NULL (internal)
    created_at    TEXT NOT NULL,                    -- RFC 3339 UTC
    available_at  TEXT,
    delete_reason TEXT CHECK (delete_reason IN ('COMPENSATION', 'CAMPAIGN', 'RETENTION', 'COMPANY_CLOSED', 'ABANDONED')),
    deleted_at    TEXT
);

-- D6: one live file per task run and kind.
CREATE UNIQUE INDEX ux_files_task_run_kind
    ON files (company_id, task_id, run, kind)
    WHERE task_id IS NOT NULL AND status IN ('PENDING', 'AVAILABLE');

CREATE INDEX ix_files_company_campaign ON files (company_id, campaign_id);
CREATE INDEX ix_files_status_created  ON files (status, created_at);
