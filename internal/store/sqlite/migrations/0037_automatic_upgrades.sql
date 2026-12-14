-- Whether Pantalan Upgrades itself to the newest Release on its daily
-- check: one row, or none for off, the default.
CREATE TABLE automatic_upgrades (
    id        INTEGER PRIMARY KEY CHECK (id = 1),
    automatic INTEGER NOT NULL
);
