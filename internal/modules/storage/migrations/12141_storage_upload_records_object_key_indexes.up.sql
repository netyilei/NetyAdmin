-- +goose Up
-- client download-url 归属查询按 object_key 定位上传记录（此前无索引=全表扫描）。
CREATE INDEX IF NOT EXISTS idx_storage_records_object_key ON storage_upload_records (object_key);
