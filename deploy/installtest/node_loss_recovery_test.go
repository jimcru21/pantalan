//go:build installtest

package installtest

import (
	"slices"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/service"
)

func (d nodeLossDrill) captureFiles(t *testing.T, files volumeDrillApp) domain.VolumeBackup {
	t.Helper()
	monitor := watchLossHTTPS(t, d.cert.route(files.node))
	monitor.awaitSamples(t, "before intentional Volume capture", 0)
	start := time.Now()
	backup := waitVolumeBackup(t, d.api, files, startVolumeBackup(t, d.api, files), domain.VolumeBackupProtected)
	protected := time.Now()
	if backup.Object.Key == "" || len(backup.Volumes) != 2 {
		t.Fatal("Volume Backup did not protect both mounts off-Node")
	}
	afterCapture := monitor.snapshot().good
	awaitRecovery(t, "verified HTTPS after intentional Volume capture", func() bool {
		s := monitor.snapshot()
		return s.good > afterCapture && (s.lastFailure.IsZero() || !s.resumed.IsZero())
	})
	monitor.stop()
	s := monitor.snapshot()
	if s.longestGap > 3*time.Second {
		t.Fatal("HTTPS monitor missed samples during the Volume capture")
	}
	t.Logf("management operation: Volume Backup protected; capture requested=%s protected=%s (elapsed %s); HTTPS good=%d failed=%d max sample gap=%s",
		lossStamp(start), lossStamp(protected), protected.Sub(start).Round(time.Millisecond), s.good, s.failures, s.longestGap.Round(time.Millisecond))
	if s.failures == 0 {
		t.Log("intentional Volume capture: no HTTPS interruption sampled at 500 ms cadence")
	} else {
		t.Logf("intentional Volume capture: first failed=%s last failed=%s first good after last failure=%s",
			lossStamp(s.firstFailure), lossStamp(s.lastFailure), lossStamp(s.resumed))
	}
	return backup
}

func (d nodeLossDrill) backupDB(t *testing.T, db httpapi.Database) domain.BackupObject {
	t.Helper()
	path := "/api/v1/databases/" + db.ID + "/backups"
	var created domain.Backup
	lossDecode(t, d.api.request(t, "POST", path, nil, nil, 201), &created)
	if created.ID == "" {
		t.Fatal("missing ID for Database Backup")
	}
	var backup domain.Backup
	awaitRecovery(t, "the selected Database Backup protected off-Node", func() bool {
		var all []domain.Backup
		lossDecode(t, d.api.request(t, "GET", path, nil, nil, 200), &all)
		for _, b := range all {
			if b.ID != created.ID {
				continue
			}
			switch b.State {
			case domain.BackupRunning:
				return false
			case domain.BackupDone:
				if b.ObjectKey == "" || b.DatabaseID != db.ID || b.Endpoint != d.cfg["endpoint"] ||
					b.Region != d.cfg["region"] || b.Bucket != d.cfg["bucket"] {
					t.Fatal("Database Backup did not record its expected off-Node coordinates")
				}
				backup = b
				return true
			default:
				t.Fatalf("Database Backup ended in %q", b.State)
			}
		}
		return false
	})
	return domain.BackupObject{Endpoint: backup.Endpoint, Region: backup.Region, Bucket: backup.Bucket, Key: backup.ObjectKey}
}

func (d nodeLossDrill) restoreDB(t *testing.T, node lossNode, object domain.BackupObject) string {
	t.Helper()
	db := d.createDB(t, node.id, "store-restored")
	path := "/api/v1/databases/" + db.ID
	var accepted httpapi.Database
	lossDecode(t, d.api.request(t, "POST", path+"/backups/restore-s3", httpapi.DatabaseS3RestoreRequest{
		Object: object, ReadCredentials: d.creds,
	}, nil, 202), &accepted)
	if accepted.ID != db.ID || accepted.Activity != domain.DatabaseRestoring {
		t.Fatal("Database S3 Restore did not enter restoring")
	}
	awaitRecovery(t, "replacement Database restore finishes", func() bool {
		var state httpapi.Database
		lossDecode(t, d.api.request(t, "GET", path, nil, nil, 200), &state)
		if state.Activity == domain.DatabaseRestoring {
			return false
		}
		if state.Activity != "" || state.State != domain.DatabaseRunning || state.RestoreError != "" || state.NodeID != node.id {
			t.Fatal("replacement Database did not return to running after restore")
		}
		return true
	})
	return d.connection(t, db)
}

func (d nodeLossDrill) restoreFiles(t *testing.T, source, replacement lossNode, files volumeDrillApp, backup domain.VolumeBackup) volumeDrillApp {
	t.Helper()
	path := files.path() + "/volume-restore"
	var preview service.VolumeRestorePreview
	lossDecode(t, d.api.request(t, "POST", path+"/preview", httpapi.VolumeRestorePreviewRequest{
		Object: &backup.Object, ReadCredentials: &d.creds, RecoveryKey: d.key.String(),
		InstallationID: d.kit.InstallationID, SigningFingerprint: d.kit.SigningFingerprint,
		ReplacementNodeID: replacement.id, FencedSourceNodeID: source.id,
	}, nil, 200), &preview)
	if preview.Confirmation == "" || preview.Target.NodeID != replacement.id || preview.Target.AppID != files.id ||
		preview.Target.AppName != files.name || preview.SourceNodeID != source.id {
		t.Fatal("Volume preview did not describe the original App, fenced source and selected replacement")
	}
	d.api.request(t, "POST", path, httpapi.VolumeRestoreConfirmation{Confirmation: preview.Confirmation, AppName: preview.Target.AppName}, nil, 204)
	getStatus := func() service.VolumeSetStatus {
		var status httpapi.VolumeRestoreStatus
		lossDecode(t, d.api.request(t, "GET", path, nil, nil, 200), &status)
		return status.Set
	}
	if held := getStatus(); held.NodeID != replacement.id || !held.Restored || !held.ActivationRequired ||
		!slices.Contains(held.FencedSourceNodeIDs, source.id) {
		t.Fatal("restored Volume set did not preserve the fence and activation hold on the replacement")
	}
	assertNoVolumeRoute(t, replacement, files.host)
	dep := d.api.deploy(t, files.path())
	var app domain.App
	lossDecode(t, d.api.request(t, "GET", files.path(), nil, nil, 200), &app)
	if app.NodeID != replacement.id || getStatus().ActivationRequired {
		t.Fatal("explicit Deployment did not activate the assigned replacement")
	}
	files.node = replacement
	lossContainer(t, replacement, dep)
	d.cert.route(replacement).await(t, volumeRevision)
	files.exec(t, `test "$(id -u):$(id -g)" = 25001:25002
		test "$(cat /data/value)" = captured
		test "$(readlink /data/sym)" = value
		test "$(cat /data/sym)" = captured
		test "$(cat /extra/value)" = companion`)
	return files
}

func (d nodeLossDrill) recoverWorkloads(t *testing.T, source lossNode, files volumeDrillApp, db httpapi.Database, near, far lossProbe) (lossNode, volumeDrillApp, lossProbe) {
	t.Helper()
	// No workload writes until both selected recovery points are protected.
	volumes := d.captureFiles(t, files)
	if volumes.NodeID != source.id {
		t.Fatal("protected Volume Backup was not from the source")
	}
	object := d.backupDB(t, db)
	files.exec(t, "printf stale >/data/value")
	d.cert.route(source).await(t, "25001:25002 stale companion")
	if r := near.sql(t, "UPDATE kept SET v = 'after-loss-point';"); r.Code != 0 {
		t.Fatal("could not change the source row after the Backup")
	}
	near.awaitRow(t, "after-loss-point")
	far.awaitRow(t, "after-loss-point")

	lost := time.Now()
	fenceVM(t, source.vm)
	if res, err := d.cert.route(source).request(t.Context()); err == nil {
		res.Body.Close()
		t.Fatalf("fenced source still answers trusted HTTPS (HTTP %d)", res.StatusCode)
	}
	retrieveRecoveryArtifact(t, d.reader, volumes.Object.Key)
	retrieveRecoveryArtifact(t, d.reader, object.Key)
	t.Logf("App Node loss requested=%s; source shut off, HTTPS unavailable, both selected objects still readable", lossStamp(lost))
	replacement := d.add(t, "app")
	replacement.assertDistinct(t, source)
	d.cert.install(t, replacement)

	dbURL := d.restoreDB(t, replacement, object)
	d.api.request(t, "PUT", far.path+"/env", httpapi.AppEnv{Env: "MARK=far\nDATABASE_URL=" + dbURL + "\n"}, nil, 200)
	far.ctr = lossContainer(t, d.control, d.api.deploy(t, far.path))
	newNear := d.probe(t, replacement, replacement.id, "near-restored", dbURL)
	newNear.awaitRow(t, "before-loss")
	far.awaitRow(t, "before-loss")
	t.Logf("Database restore verified by both Internal-name clients (loss to verification %s)", time.Since(lost).Round(time.Millisecond))

	files = d.restoreFiles(t, source, replacement, files, volumes)
	newNear.awaitHTTP(t, "files:8080/cgi-bin/data", volumeRevision)
	far.awaitHTTP(t, "files:8080/cgi-bin/data", volumeRevision)
	assertVMFenced(t, source.vm)
	t.Logf("App restore verified by non-root reads, both Internal-name clients and trusted HTTPS with the original leaf (loss to verification %s)", time.Since(lost).Round(time.Millisecond))
	return replacement, files, far
}
