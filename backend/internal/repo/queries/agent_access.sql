-- name: AuditAgentAccess :exec
INSERT INTO agent_access_audit
    (principal_kind, user_id, application_id, credential_id, tool, request_id, status, result_count, duration_ms)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9);
