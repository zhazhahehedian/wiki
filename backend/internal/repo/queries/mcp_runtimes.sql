-- name: RuntimeVersion :one
SELECT * FROM capability_versions WHERE id=$1 AND published_at IS NOT NULL;

-- name: GetMCPRuntime :one
SELECT * FROM mcp_runtimes WHERE version_id=$1;

-- name: SaveMCPRuntime :one
INSERT INTO mcp_runtimes(version_id,instance_id,runtime,entrypoint,status,action,revision)
VALUES ($1,$2,$3,$4,$5,$6,1)
ON CONFLICT(version_id) DO UPDATE SET
    instance_id=excluded.instance_id,runtime=excluded.runtime,entrypoint=excluded.entrypoint,
    status=excluded.status,action=excluded.action,revision=mcp_runtimes.revision+1,message='',updated_at=now(),cleanup_failures=0
WHERE mcp_runtimes.revision=sqlc.arg(expected)::bigint
RETURNING *;

-- name: FinishMCPRuntime :execrows
UPDATE mcp_runtimes SET status=$3, message=$4,updated_at=now(),revision=revision+1,
    cleanup_failures=CASE WHEN $3='failed' AND action IN ('remove','stop') THEN LEAST(cleanup_failures+1, 7) ELSE 0 END
WHERE version_id=$1 AND revision=$2;

-- name: RetireMCPRuntime :execrows
UPDATE mcp_runtimes SET status='removing',action='remove',revision=revision+1,message='',updated_at=now(),cleanup_failures=0
WHERE version_id=$1 AND status NOT IN ('none','removing');

-- name: PendingMCPRuntimes :many
SELECT * FROM mcp_runtimes WHERE
  status IN ('deploying','starting','stopping','removing') OR
  (status='failed' AND action IN ('remove','stop') AND updated_at < now()-interval '1 minute' * LEAST(60, power(2, cleanup_failures-1)))
ORDER BY updated_at LIMIT 128;

-- name: GetRuntimeWork :one
SELECT sqlc.embed(r),sqlc.embed(v),
    (c.is_live AND c.current_version_id=v.id)::boolean AS live
FROM mcp_runtimes r JOIN capability_versions v ON r.version_id=v.id
JOIN capabilities c ON c.id=v.capability_id WHERE r.version_id=$1 AND r.revision=$2;
