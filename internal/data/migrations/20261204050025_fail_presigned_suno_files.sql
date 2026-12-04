-- +goose Up
-- Files no longer take an upload_url: uploads come through POST /v0/files.
-- Fail the files still waiting for (or copying in) one, so that the purge
-- removes them with the other failed files. The upload_expires_at column,
-- its index and the 'awaiting_upload' / 'presigned' check values stay for
-- the release before this one, which reads them; the next release drops
-- them.
UPDATE "suno_files"
SET "status" = 'error',
    "error_code" = 'upload_missing',
    "error_message" = 'upload_url is no longer supported; upload the file again',
    "updated_at" = NOW()
WHERE "source" = 'presigned' AND "status" IN ('awaiting_upload', 'processing');

-- +goose Down
-- Failed files cannot be made to wait again: a no-op.
SELECT 1;
