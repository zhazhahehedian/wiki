-- name: ListManagedFeishu :many
SELECT id,app_id,enabled,allow_groups,revision,updated_at,
 CASE WHEN NOT enabled THEN 'disabled' WHEN lease_until<=now() THEN 'connecting' ELSE status END::text AS status
FROM agent_feishu_bots WHERE agent_id=$1 ORDER BY app_id;

-- name: CreateManagedFeishu :one
INSERT INTO agent_feishu_bots(id,agent_id,app_id,secret_ciphertext,bot_open_id,enabled,allow_groups)
VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (app_id) DO NOTHING RETURNING id;

-- name: GetManagedFeishu :one
SELECT * FROM agent_feishu_bots WHERE agent_id=$1 AND id=$2;

-- name: UpdateManagedFeishu :execrows
UPDATE agent_feishu_bots SET enabled=$4,allow_groups=$5,secret_ciphertext=$6,bot_open_id=$7,
    revision=revision+1,updated_at=now(),lease_owner='',lease_until=now(),status='connecting'
WHERE id=$1 AND agent_id=$2 AND revision=$3;

-- name: DeleteManagedFeishu :execrows
DELETE FROM agent_feishu_bots WHERE id=$1 AND agent_id=$2 AND revision=$3;

-- name: LeaseManagedFeishu :many
UPDATE agent_feishu_bots SET lease_owner=$1,lease_until=clock_timestamp()+interval '20 seconds',
 status=CASE WHEN lease_owner=$1 THEN status ELSE 'connecting' END
WHERE enabled AND (lease_until<=clock_timestamp() OR lease_owner=$1) RETURNING *;

-- name: ReleaseManagedFeishu :exec
UPDATE agent_feishu_bots SET lease_owner='',lease_until=now() WHERE lease_owner=$1;

-- name: StatusManagedFeishu :exec
UPDATE agent_feishu_bots SET status=$4 WHERE id=$1 AND revision=$2 AND lease_owner=$3 AND enabled;

-- name: LockFeishuScope :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(scope)::text, 39142));

-- name: EnqueueManagedFeishu :one
INSERT INTO agent_feishu_inbox(message_hash,scope_hash,bot_id,bot_revision,version,ciphertext)
SELECT sqlc.arg(message_hash),sqlc.arg(scope_hash),b.id,b.revision,a.published_version,sqlc.arg(ciphertext)
FROM agent_feishu_bots b JOIN managed_agents a ON a.id=b.agent_id
WHERE b.id=sqlc.arg(bot_id) AND b.revision=sqlc.arg(bot_revision)
 AND b.enabled AND b.lease_owner=sqlc.arg(lease_owner) AND b.lease_until>clock_timestamp()
 AND a.is_live AND a.running AND (NOT sqlc.arg(is_group)::boolean OR b.allow_groups)
ON CONFLICT(message_hash) DO NOTHING RETURNING id;

-- name: LoadManagedFeishuJob :one
SELECT sqlc.embed(i),sqlc.embed(b),
 EXISTS(SELECT 1 FROM agent_feishu_inbox x WHERE x.scope_hash=i.scope_hash AND x.id<i.id
     AND x.outcome='pending' AND x.created_at>now()-interval '3 minutes') AS queue_busy
FROM agent_feishu_inbox i JOIN agent_feishu_bots b ON b.id=i.bot_id AND b.revision=i.bot_revision
 JOIN managed_agents a ON a.id=b.agent_id
WHERE i.id=$1 AND i.outcome='pending' AND i.created_at>now()-interval '3 minutes'
 AND b.enabled AND a.running AND a.is_live AND a.published_version=i.version;

-- name: CheckManagedFeishuJob :one
SELECT EXISTS(SELECT 1 FROM agent_feishu_bots b JOIN managed_agents a ON a.id=b.agent_id
 WHERE b.id=$1 AND b.revision=$2 AND b.enabled AND a.is_live AND a.running AND a.published_version=$3);

-- name: FinishManagedFeishuJob :exec
UPDATE agent_feishu_inbox SET ciphertext=''::bytea,outcome=$2 WHERE id=$1 AND outcome='pending';

-- name: ExpireManagedFeishuJobs :exec
UPDATE agent_feishu_inbox SET ciphertext=''::bytea,outcome='expired'
WHERE outcome='pending' AND created_at < now()-interval '4 minutes';

-- name: PurgeManagedFeishuJobs :exec
DELETE FROM agent_feishu_inbox WHERE created_at < now()-interval '24 hours';
