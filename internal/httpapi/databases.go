package httpapi

import (
	"context"
	"mime"
	"net/http"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// DatabaseSettings is the body of POST /api/v1/databases. Size is
// optional: small. A Redis Database has no username or database name,
// and only it has Persistence.
type DatabaseSettings struct {
	ProjectID    string        `json:"project_id"`
	NodeID       string        `json:"node_id,omitempty"`
	Name         string        `json:"name"`
	Engine       domain.Engine `json:"engine" tstype:"domain.Engine"`
	Version      string        `json:"version"`
	Size         domain.Size   `json:"size,omitempty" tstype:"domain.Size"`
	Username     string        `json:"username,omitempty"`
	DatabaseName string        `json:"database_name,omitempty"`
	Password     string        `json:"password"`
	Persistence  *bool         `json:"persistence,omitempty"`
}

// Database is how every Database response shows a Database: its
// settings but the password, and its Internal name.
type Database struct {
	domain.Database `tstype:",extends"`
	InternalName    string `json:"internal_name"`
}

// DatabaseConnection is the answer of
// GET /api/v1/databases/{id}/connection, the only one that holds the
// Database's password.
type DatabaseConnection struct {
	Password string `json:"password"`
	URL      string `json:"url"`
}

// DatabasePassword is the body of POST /api/v1/databases/{id}/password:
// the new password, under the same rules as at creation.
type DatabasePassword struct {
	Password string `json:"password"`
}

// DatabaseSize is the body of PUT /api/v1/databases/{id}/size: one of
// the five Sizes.
type DatabaseSize struct {
	Size domain.Size `json:"size" tstype:"domain.Size"`
}

// BackupSchedule is the body of PUT /api/v1/databases/{id}/backup-schedule:
// whether the Database is backed up at 02:00 each day, and how many of
// those scheduled Backups are kept, from 1 to 30.
type BackupSchedule struct {
	DailyBackups bool `json:"daily_backups"`
	KeepBackups  int  `json:"keep_backups"`
}

// DatabaseStorage is the answer of GET /api/v1/databases/{id}/storage:
// how many bytes the Database's data takes on the Node. Reading it is
// slow (a second or so), so it isn't part of every Database response.
type DatabaseStorage struct {
	Used int64 `json:"used"`
}

func databaseOf(db domain.Database) Database {
	return Database{Database: db, InternalName: domain.InternalName(db.Name)}
}

// listDatabases lists every Database, or with ?project_id= only that
// Project's.
func (h *handler) listDatabases(w http.ResponseWriter, r *http.Request) {
	dbs, err := h.deps.Databases.List(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	if project := r.URL.Query().Get("project_id"); project != "" {
		dbs = slices.DeleteFunc(dbs, func(db domain.Database) bool { return db.ProjectID != project })
	}
	items := make([]Database, len(dbs))
	for i, db := range dbs {
		items[i] = databaseOf(db)
	}
	h.writeJSON(w, http.StatusOK, items)
}

func (h *handler) createDatabase(w http.ResponseWriter, r *http.Request) {
	var req DatabaseSettings
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	db, err := h.deps.Databases.Create(r.Context(), domain.Database{
		ProjectID: req.ProjectID, NodeID: req.NodeID, Name: req.Name, Engine: req.Engine, Version: req.Version, Size: req.Size,
		Username: req.Username, DatabaseName: req.DatabaseName, Password: req.Password, Persistence: req.Persistence,
	})
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, databaseOf(db))
}

func (h *handler) getDatabase(w http.ResponseWriter, r *http.Request) {
	db, err := h.deps.Databases.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, databaseOf(db))
}

func (h *handler) databaseConnection(w http.ResponseWriter, r *http.Request) {
	db, err := h.deps.Databases.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, DatabaseConnection{Password: db.Password, URL: service.ConnectionURL(db)})
}

func (h *handler) databaseStorage(w http.ResponseWriter, r *http.Request) {
	used, err := h.deps.Databases.StorageUsed(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, DatabaseStorage{Used: used})
}

// databaseAction answers a Stop, Start or Restart with the Database as
// the action left it.
func (h *handler) databaseAction(action func(ctx context.Context, id string) (domain.Database, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db, err := action(r.Context(), r.PathValue("id"))
		if err != nil {
			h.writeError(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, databaseOf(db))
	}
}

// noContent answers 204 once action on the App or Database with the
// path's ID is done: a Database's Delete (which takes no typed name:
// confirming is the Dashboard's), or dismissing a notice.
func (h *handler) noContent(action func(ctx context.Context, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := action(r.Context(), r.PathValue("id")); err != nil {
			h.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// changeDatabasePassword answers no content: the new password is
// read, as any password, from the connection route.
func (h *handler) changeDatabasePassword(w http.ResponseWriter, r *http.Request) {
	var req DatabasePassword
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Databases.ChangePassword(r.Context(), r.PathValue("id"), req.Password); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// changeDatabaseSize answers the Database as the change left it:
// starting again at its new Size, or still stopped.
func (h *handler) changeDatabaseSize(w http.ResponseWriter, r *http.Request) {
	var req DatabaseSize
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	db, err := h.deps.Databases.ChangeSize(r.Context(), r.PathValue("id"), req.Size)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, databaseOf(db))
}

func (h *handler) setBackupSchedule(w http.ResponseWriter, r *http.Request) {
	var req BackupSchedule
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	db, err := h.deps.Databases.SetBackupSchedule(r.Context(), r.PathValue("id"), req.DailyBackups, req.KeepBackups)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, databaseOf(db))
}

// listBackups answers the Database's Backups, newest first.
func (h *handler) listBackups(w http.ResponseWriter, r *http.Request) {
	backups, err := h.deps.Databases.Backups(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, backups)
}

// backUp starts a manual Backup and answers it, running.
func (h *handler) backUp(w http.ResponseWriter, r *http.Request) {
	b, err := h.deps.Databases.BackUp(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, b)
}

// downloadBackup serves a Backup's file as stored.
func (h *handler) downloadBackup(w http.ResponseWriter, r *http.Request) {
	f, name, err := h.deps.Databases.BackupFile(r.Context(), r.PathValue("id"), r.PathValue("backupID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// restoreBackup starts a restore of one of the Database's own Backups
// and answers the Database, restoring. It takes no typed name:
// confirming is the Dashboard's.
func (h *handler) restoreBackup(w http.ResponseWriter, r *http.Request) {
	db, err := h.deps.Databases.Restore(r.Context(), r.PathValue("id"), r.PathValue("backupID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, databaseOf(db))
}

type DatabaseS3RestoreRequest struct {
	Object          domain.BackupObject          `json:"object"`
	ReadCredentials VolumeRestoreReadCredentials `json:"read_credentials"`
}

func (h *handler) restoreS3Backup(w http.ResponseWriter, r *http.Request) {
	var input DatabaseS3RestoreRequest
	if decodeJSON(w, r, &input) != nil {
		h.writeError(w, domain.InvalidField("object", "Supply a valid Database S3 Restore request."))
		return
	}
	db, err := h.deps.Databases.RestoreS3(r.Context(), r.PathValue("id"), input.Object, service.VolumeRestoreCredentials(input.ReadCredentials))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, databaseOf(db))
}

// databaseStats answers the running Database's memory and CPU, read as
// the Node's containers tab reads them.
func (h *handler) databaseStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	db, err := h.deps.Databases.Get(ctx, r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeContainerStats(w, r, db.NodeID, domain.DatabaseLabel, db.ID, service.ErrDatabaseNotRunning)
}

func (h *handler) deleteBackup(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Databases.DeleteBackup(r.Context(), r.PathValue("id"), r.PathValue("backupID")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
