-- Every existing session was issued without an authenticator.
DELETE FROM sessions;
ALTER TABLE admin ADD COLUMN auth_state TEXT NOT NULL DEFAULT '{}';
