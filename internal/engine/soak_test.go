//go:build soak

package engine

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A minute at the payload rate of 921600 baud 8N1. TCP supplies the byte
// stream, so this checks the engine and recorder independently of UART drivers.
func TestSustainedCapture(t *testing.T)      { sustainedCapture(t, false) }
func TestSustainedTimedCapture(t *testing.T) { sustainedCapture(t, true) }

func sustainedCapture(t *testing.T, timed bool) {
	e := New()
	const batches = 600
	const batchSize = 9216
	const stride = 32
	const rows = batchSize / stride
	const triggerBatch = batches / 2
	l := listen(t)
	defer e.Close()
	path := filepath.Join(t.TempDir(), "trace.raw")
	if err := e.StartRecording(path); err != nil {
		t.Fatal(err)
	}
	cfg := config(l.Addr().String())
	cfg.TimedCapture = timed
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	mark, err := e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	match := make(chan error, 1)
	go func() {
		hit, err := e.WaitForLog(t.Context(), Query{Text: `^HardFault PC=0x08001234`, Regex: true}, &mark, true)
		if err == nil && hit.Line.ID != triggerBatch*rows+1 {
			err = fmt.Errorf("waiter matched %d", hit.Line.ID)
		}
		match <- err
	}()
	if err := conn.SetWriteDeadline(time.Now().Add(80 * time.Second)); err != nil {
		t.Fatal(err)
	}
	expected := sha256.New()
	start := time.Now()
	var cursor, version, epoch uint64
	var batch bytes.Buffer
	batch.Grow(batchSize)
	for i := 0; i < batches; i++ {
		batch.Reset()
		for j := 0; j < rows; j++ {
			if i == triggerBatch && j == 0 {
				fmt.Fprintf(&batch, "%-31s\n", "HardFault PC=0x08001234")
			} else {
				fmt.Fprintf(&batch, "[info] sample=%06d  V=3.30   \n", i*rows+j)
			}
		}
		if batch.Len() != batchSize {
			t.Fatalf("batch size %d", batch.Len())
		}
		time.Sleep(time.Until(start.Add(time.Duration(i+1) * 100 * time.Millisecond)))
		write(t, conn, batch.Bytes())
		write(t, expected, batch.Bytes())
		// No UI consumer for twenty seconds, including the trigger.
		if i >= 200 && i < 400 {
			continue
		}
		v := e.Update(version, cursor, epoch, false)
		if v.Status.Error != "" || v.Recording.Error != "" {
			t.Fatal(v.Status, v.Recording)
		}
		if f := v.Frame; f != nil {
			if f.Stats.DroppedBytes != 0 || f.Stats.Memory > 16<<20 || len(f.Lines) > 400 {
				t.Fatal(f.Stats)
			}
			epoch, version = f.Epoch, f.Version
			if len(f.Lines) > 0 {
				cursor = f.Lines[len(f.Lines)-1].ID
			}
		}
	}
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "final frame", func() bool {
		v := e.Poll(0)
		return v.Status.State == "DISCONNECTED" && strings.Contains(v.Status.Error, "EOF") &&
			len(v.Frame.Lines) > 0 && v.Frame.Lines[len(v.Frame.Lines)-1].ID == batches*rows
	})
	e.StopRecording()
	if err := <-match; err != nil {
		t.Fatal(err)
	}
	v := e.Poll(0)
	s := v.Frame.Stats
	if s.RX != batches*batchSize || s.DroppedBytes != 0 || s.Lines != 10000 || s.Evicted != batches*rows-10000 ||
		v.Recording.Bytes != s.RX || v.Recording.Dropped != 0 || v.Recording.Error != "" {
		t.Fatal(s, v.Recording)
	}
	c, err := e.Capture(1)
	if err != nil || !c.Complete || c.TriggerID != triggerBatch*rows+1 || c.Timed != timed {
		t.Fatal(c.TriggerID, c.Before, c.After, c.Reason, err)
	}
	if timed {
		if c.BeforeReason != "" || c.Before < rows || c.After < rows-1 || len(c.Lines) != c.Before+1+c.After || c.Lines[c.Before].ID != c.TriggerID {
			t.Fatal(c.Before, c.After, c.BeforeReason)
		}
		t.Logf("timed before=%d after=%d", c.Before, c.After)
	} else if c.Before != 100 || c.After != 30 {
		t.Fatal(c.TriggerID, c.Before, c.After, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	actual := sha256.New()
	if _, err = io.Copy(actual, f); err != nil {
		t.Error(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual.Sum(nil), expected.Sum(nil)) {
		t.Fatal("recorder mismatch")
	}
	t.Logf("elapsed=%s rx=%d dropped=%d evicted=%d ring=%d trigger=%d sha256=%x", time.Since(start), s.RX, s.DroppedBytes, s.Evicted, s.Memory, c.TriggerID, actual.Sum(nil))
}
