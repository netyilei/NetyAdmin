-- +goose Up
-- 发布后补登记（12753/12754 已执行文件不可改——checksum 纪律；本文件幂等）。
-- gw_apis 唯一键=(method,path)：dev 环境可能已手工登记同 path（不同 id），
-- 故用无 target 的 ON CONFLICT DO NOTHING；绑定按 method+path 解析实际 id，
-- 避免「固定 id 未插入、绑定指向不存在行」。
INSERT INTO gw_apis (id, method, path, name, grp, description, status) VALUES
    ('gw-api-post-storage-download-url', 'POST', '/client/v1/storage/download-url',
     '对象下载 URL（presigned GET）', 'storage', '', 1)
ON CONFLICT DO NOTHING;

INSERT INTO gw_scope_apis (scope_id, api_id)
SELECT 'gw-scope-storage_rw', id FROM gw_apis
WHERE method = 'POST' AND path = '/client/v1/storage/download-url'
ON CONFLICT DO NOTHING;
