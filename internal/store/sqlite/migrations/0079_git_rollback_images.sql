ALTER TABLE deployments ADD COLUMN image_id TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN registry_image TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN rollback_of TEXT NOT NULL DEFAULT '';

CREATE INDEX managed_local_images_by_tag ON managed_local_images (node_id, tag, image_id);

-- A managed link was recorded from the exact Deployment container. Never infer
-- a historical image ID from the tag's current target or from multiple links.
UPDATE deployments AS dep SET image_id = COALESCE((
    SELECT min(managed.image_id)
    FROM managed_local_images AS managed
    WHERE managed.node_id = dep.node_id AND managed.tag = 'docker.io/' || dep.image
    HAVING count(*) = 1 AND length(min(managed.image_id)) = 71
        AND substr(min(managed.image_id), 1, 7) = 'sha256:'
        AND substr(min(managed.image_id), 8) NOT GLOB '*[^0-9a-f]*'
), '')
WHERE dep.build_type IN ('dockerfile', 'railpack') AND dep.status IN ('live', 'superseded')
    AND dep.image = 'pantalan/' || dep.app_id || ':' || dep.id;

CREATE INDEX successful_git_images_by_app ON deployments (app_id, image_id, node_id)
    WHERE status IN ('live', 'superseded') AND build_type IN ('dockerfile', 'railpack') AND image_id != '';

CREATE VIEW git_rollback_images AS
    SELECT dep.app_id, COALESCE(NULLIF(apps.node_id, ''), 'node') AS node_id, dep.image_id,
        max(dep.node_id = COALESCE(NULLIF(apps.node_id, ''), 'node')) AS on_current_node,
        max(dep.status = 'live' AND dep.node_id = COALESCE(NULLIF(apps.node_id, ''), 'node')) AS live,
        max(COALESCE(dep.finished_at, dep.created_at)) AS last_success
    FROM deployments AS dep JOIN apps ON apps.id = dep.app_id
    WHERE dep.status IN ('live', 'superseded') AND dep.build_type IN ('dockerfile', 'railpack') AND dep.image_id != ''
    GROUP BY dep.app_id, dep.image_id;

CREATE TABLE git_retained_images (
    app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    image_id TEXT NOT NULL,
    PRIMARY KEY (app_id, node_id, image_id)
);
CREATE INDEX git_retained_images_by_node ON git_retained_images (node_id, image_id);

INSERT INTO git_retained_images (app_id, node_id, image_id)
SELECT app_id, node_id, image_id FROM (
    SELECT *, row_number() OVER (PARTITION BY app_id ORDER BY live DESC, last_success DESC, image_id DESC) AS position
    FROM git_rollback_images
) WHERE position <= 5 AND on_current_node;

-- Remember deletions we saw without discarding immutable Deployment identity.
CREATE TABLE removed_local_images (
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    image_id TEXT NOT NULL,
    PRIMARY KEY (node_id, image_id)
);
