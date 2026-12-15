-- The Dashboard Domain: one row, or none when the Dashboard has none.
-- It shares one hostname space with the Apps' Domains, case aside: the
-- triggers refuse a hostname the other has.
CREATE TABLE dashboard_domain (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    hostname TEXT NOT NULL COLLATE NOCASE -- stored lowercase
);

-- The hostnames the Dashboard Domain had and has no longer: a GitHub
-- Connection may still send its pushes there.
CREATE TABLE former_dashboard_domains (
    hostname TEXT PRIMARY KEY COLLATE NOCASE
);

CREATE TRIGGER domain_is_not_the_dashboard_domain BEFORE INSERT ON domains
WHEN EXISTS (SELECT 1 FROM dashboard_domain WHERE hostname = NEW.hostname)
BEGIN
    SELECT RAISE(ABORT, 'the hostname is the Dashboard Domain');
END;

CREATE TRIGGER dashboard_domain_is_no_domain BEFORE INSERT ON dashboard_domain
WHEN EXISTS (SELECT 1 FROM domains WHERE hostname = NEW.hostname)
BEGIN
    SELECT RAISE(ABORT, 'an App has the hostname');
END;

CREATE TRIGGER dashboard_domain_change_is_no_domain BEFORE UPDATE ON dashboard_domain
WHEN EXISTS (SELECT 1 FROM domains WHERE hostname = NEW.hostname)
BEGIN
    SELECT RAISE(ABORT, 'an App has the hostname');
END;
