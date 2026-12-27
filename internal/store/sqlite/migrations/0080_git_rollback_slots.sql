INSERT OR IGNORE INTO git_retained_images (app_id, node_id, image_id)
SELECT app_id, node_id, image_id FROM (
    SELECT app_id, node_id, image_id,
        row_number() OVER (PARTITION BY app_id ORDER BY live DESC, last_success DESC, image_id DESC) AS position
    FROM git_rollback_images
) WHERE position <= 5;
