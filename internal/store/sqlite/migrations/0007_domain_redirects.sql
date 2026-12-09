-- A Domain may redirect to another Domain of its App that serves it
-- (see GLOSSARY.md). NULL: the Domain serves.
ALTER TABLE domains ADD COLUMN redirect_to TEXT;
