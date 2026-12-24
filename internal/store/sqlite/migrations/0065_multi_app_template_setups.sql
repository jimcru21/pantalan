-- The old App, Volume, and Deployment checkpoints are steps 1, 2, and 3
-- in the new order too, so completed and interrupted Setups keep their step.
UPDATE template_setups
SET plan = json_remove(json_set(CAST(plan AS TEXT), '$.Apps', json_array(json_object(
    'Key', json_extract(CAST(plan AS TEXT), '$.App.name'),
    'App', json_extract(CAST(plan AS TEXT), '$.App'),
    'Volumes', json_array(json_extract(CAST(plan AS TEXT), '$.Volume')),
    'DeploymentID', json_extract(CAST(plan AS TEXT), '$.DeploymentID')
))), '$.App', '$.Volume', '$.DeploymentID');
