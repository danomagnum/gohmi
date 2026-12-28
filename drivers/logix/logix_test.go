package logix

import (
	"testing"
	"time"
)

// 127.0.0.1 won't have a controller on it, so every real read fails right away.
func offlineDriver() *LogixDriver {
	return NewLogixDriver("test", "127.0.0.1", "1,0", time.Second)
}

func TestScanPurgesExpiredTags(t *testing.T) {
	drv := offlineDriver()
	now := time.Now()
	old := now.Add(-2 * scanExpiry)
	drv.on_scan["old1"] = &readdata{lastreq: old, lastread: now}
	drv.on_scan["old2"] = &readdata{lastreq: old, lastread: now}
	drv.on_scan["current"] = &readdata{lastreq: now, lastread: now}

	drv.scan() // used to crash the whole process with an unlock of an unlocked mutex

	if len(drv.on_scan) != 1 || drv.on_scan["current"] == nil {
		t.Errorf("expected only 'current' to be left on scan, got %v", drv.on_scan)
	}
	if !drv.m.TryLock() {
		t.Error("scan left the driver locked")
	}
}

func TestReadReportsStaleValues(t *testing.T) {
	drv := offlineDriver()
	now := time.Now()
	drv.on_scan["fresh"] = &readdata{lastreq: now, lastread: now, value: 1}
	drv.on_scan["stale"] = &readdata{lastreq: now, lastread: now.Add(-time.Minute), value: 2}

	if val, err := drv.Read("fresh"); err != nil || val != 1 {
		t.Errorf("fresh tag: got %v, %v", val, err)
	}
	if val, err := drv.Read("stale"); err == nil {
		t.Errorf("stale tag should return an error, got %v", val)
	}
}
