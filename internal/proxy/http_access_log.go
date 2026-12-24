package proxy

import (
	"container/list"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const (
	accessRowsPerApp   = 200
	accessRowsPerProxy = 1024
)

type accessLogs struct {
	mu sync.Mutex
	// App capture membership is read under Proxy.mu, along with the route.
	// Writers hold both locks, in that order. Rows only need mu.
	apps map[string]*appAccessLog
	rows list.List
}

type appAccessLog struct {
	session    string
	generation string
	active     bool
	rows       list.List
}

type accessRow struct {
	entry domain.HTTPAccessEntry
	app   *appAccessLog
	inApp *list.Element
}

// SetHTTPAccessApps preserves each unchanged capture session across route changes.
func (p *Proxy) SetHTTPAccessApps(sessions map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	logs := &p.access
	logs.mu.Lock()
	defer logs.mu.Unlock()
	for id, app := range logs.apps {
		if sessions[id] == app.session {
			continue
		}
		app.active = false // an in-flight response must not enter this or a later generation
		for oldest := app.rows.Front(); oldest != nil; oldest = app.rows.Front() {
			logs.remove(oldest.Value.(*list.Element))
		}
		delete(logs.apps, id)
	}
	for id, session := range sessions {
		if session == "" || logs.apps[id] != nil {
			continue
		}
		if logs.apps == nil {
			logs.apps = make(map[string]*appAccessLog)
		}
		logs.apps[id] = &appAccessLog{session: session, generation: domain.NewID(), active: true}
	}
}

func (p *Proxy) ReadHTTPAccessLog(id, session string) service.HTTPAccessLogSnapshot {
	logs := &p.access
	logs.mu.Lock()
	defer logs.mu.Unlock()
	app := logs.apps[id]
	if app == nil {
		return service.HTTPAccessLogSnapshot{Current: session == ""}
	}
	if app.session != session {
		return service.HTTPAccessLogSnapshot{}
	}
	entries := make([]domain.HTTPAccessEntry, 0, app.rows.Len())
	for row := app.rows.Front(); row != nil; row = row.Next() {
		entries = append(entries, row.Value.(*list.Element).Value.(*accessRow).entry)
	}
	return service.HTTPAccessLogSnapshot{Current: true, Generation: app.generation, Entries: entries}
}

func (logs *accessLogs) record(app *appAccessLog, r *http.Request, host string, start time.Time, status int) {
	if app == nil || status == 499 && r.Context().Err() != nil {
		return
	}
	at := time.Now()
	logs.mu.Lock()
	defer logs.mu.Unlock()
	if !app.active {
		return
	}
	if app.rows.Len() == accessRowsPerApp {
		logs.remove(app.rows.Front().Value.(*list.Element))
	}
	if logs.rows.Len() == accessRowsPerProxy {
		logs.remove(logs.rows.Front())
	}
	row := &accessRow{app: app, entry: domain.HTTPAccessEntry{
		At: at.UTC(), Method: boundedField(r.Method, 32), Domain: boundedField(host, 253), Path: boundedField(r.URL.Path, 1024),
		Status: status, FirstResponseMS: float64(at.Sub(start)) / float64(time.Millisecond),
	}}
	row.inApp = app.rows.PushBack(logs.rows.PushBack(row))
}

func (logs *accessLogs) remove(element *list.Element) {
	row := logs.rows.Remove(element).(*accessRow)
	row.app.rows.Remove(row.inApp)
}

func boundedField(s string, max int) string {
	if len(s) > max {
		for max > 0 && !utf8.RuneStart(s[max]) {
			max--
		}
		s = s[:max]
	}
	// Method and path may share the allocation containing the full request target.
	return strings.Clone(s)
}
