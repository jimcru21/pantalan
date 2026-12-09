-- An App's one required domain becomes its first Domain, and an App may
-- have any number of them, none included (see GLOSSARY.md).
--
-- SQLite can't drop a UNIQUE column, so apps is rebuilt without it. With
-- foreign keys on, apps can only be dropped once nothing points at it,
-- so deployments is set aside and rebuilt too.
CREATE TABLE old_app_domains AS SELECT id, domain, created_at FROM apps;
CREATE TABLE old_deployments AS SELECT * FROM deployments;
DROP TABLE deployments;

CREATE TABLE new_apps (
    id         TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects (id),
    name       TEXT NOT NULL,
    -- domain.InternalName(name): the App's name on its Project's network
    internal_name TEXT NOT NULL,
    repo_url   TEXT NOT NULL,
    branch     TEXT NOT NULL,
    build_type TEXT NOT NULL,
    port       INTEGER NOT NULL, -- 0: detect it
    dockerfile_path TEXT NOT NULL DEFAULT '', -- '': Dockerfile
    docker_context  TEXT NOT NULL DEFAULT '', -- '': the Dockerfile's folder
    build_stage     TEXT NOT NULL DEFAULT '', -- '': the last stage
    env        TEXT NOT NULL DEFAULT '{}', -- JSON object, name to value
    created_at TEXT NOT NULL,
    image             TEXT NOT NULL DEFAULT '', -- the Image an App with build_type 'image' pulls
    registry_username TEXT NOT NULL DEFAULT '', -- both '' to pull anonymously
    registry_password TEXT NOT NULL DEFAULT '',
    UNIQUE (project_id, internal_name)
);
INSERT INTO new_apps (id, project_id, name, internal_name, repo_url, branch, build_type, port,
        dockerfile_path, docker_context, build_stage, env, created_at, image, registry_username, registry_password)
    SELECT id, project_id, name, internal_name, repo_url, branch, build_type, port,
        dockerfile_path, docker_context, build_stage, env, created_at, image, registry_username, registry_password
    FROM apps;
DROP TABLE apps;
ALTER TABLE new_apps RENAME TO apps;

CREATE TABLE deployments (
    id           TEXT PRIMARY KEY,
    app_id       TEXT NOT NULL REFERENCES apps (id),
    ref          TEXT NOT NULL,
    commit_sha   TEXT NOT NULL DEFAULT '',
    image        TEXT NOT NULL DEFAULT '',
    container_id TEXT NOT NULL DEFAULT '',
    upstream     TEXT NOT NULL DEFAULT '',
    port         INTEGER NOT NULL DEFAULT 0,
    status       TEXT NOT NULL,
    error        TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    finished_at  TEXT,
    -- The Source the Deployment runs (see 0005_deployment_sources.sql).
    build_type      TEXT NOT NULL DEFAULT '',
    repo_url        TEXT NOT NULL DEFAULT '',
    dockerfile_path TEXT NOT NULL DEFAULT '',
    docker_context  TEXT NOT NULL DEFAULT '',
    build_stage     TEXT NOT NULL DEFAULT ''
);
INSERT INTO deployments (id, app_id, ref, commit_sha, image, container_id, upstream, port, status, error, created_at, finished_at,
        build_type, repo_url, dockerfile_path, docker_context, build_stage)
    SELECT id, app_id, ref, commit_sha, image, container_id, upstream, port, status, error, created_at, finished_at,
        build_type, repo_url, dockerfile_path, docker_context, build_stage
    FROM old_deployments;
DROP TABLE old_deployments;
CREATE INDEX deployments_by_app ON deployments (app_id, created_at);

CREATE TABLE domains (
    hostname   TEXT PRIMARY KEY COLLATE NOCASE, -- stored lowercase
    app_id     TEXT NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL
);
CREATE INDEX domains_by_app ON domains (app_id);
INSERT INTO domains (hostname, app_id, created_at) SELECT lower(domain), id, created_at FROM old_app_domains;
DROP TABLE old_app_domains;
