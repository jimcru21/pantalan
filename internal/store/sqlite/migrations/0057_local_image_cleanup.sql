CREATE TABLE local_image_cleanup (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1))
);
INSERT INTO local_image_cleanup (id) VALUES (1);

CREATE TABLE local_image_observations (
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    image_id TEXT NOT NULL,
    unused_since TEXT NOT NULL,
    PRIMARY KEY (node_id, image_id)
);

CREATE TABLE managed_local_images (
    node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    image_id TEXT NOT NULL,
    tag TEXT NOT NULL,
    PRIMARY KEY (node_id, image_id, tag)
);

CREATE TABLE local_image_cleanup_outcomes (
    node_id TEXT PRIMARY KEY NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    at TEXT NOT NULL,
    status TEXT NOT NULL,
    reason TEXT NOT NULL,
    removed INTEGER NOT NULL
);
