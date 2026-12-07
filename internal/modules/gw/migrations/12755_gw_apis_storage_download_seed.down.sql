-- +goose Down
-- 先按 path 解绑（手工登记的异 id 行同样属于本路径授权面），再删本 seed 自己的行。
DELETE FROM gw_scope_apis
WHERE scope_id = 'gw-scope-storage_rw'
  AND api_id IN (
    SELECT id FROM gw_apis
    WHERE method = 'POST' AND path = '/client/v1/storage/download-url'
  );
DELETE FROM gw_apis
WHERE id = 'gw-api-post-storage-download-url'
  AND method = 'POST' AND path = '/client/v1/storage/download-url';
