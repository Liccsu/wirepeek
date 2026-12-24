package app

import (
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/timeline"
	"github.com/Liccsu/wirepeek/internal/transport"
	"golang.org/x/sys/unix"
)

func jointPTY(t *testing.T, baud int) (*os.File, transport.Config) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	master := os.NewFile(uintptr(fd), "ptmx")
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	return master, transport.Config{Kind: "serial", Port: fmt.Sprintf("/dev/pts/%d", number),
		Baud: baud, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 1500, ReceiveEncoding: "utf-8"}
}

func TestMixedChannelArchive(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	defer app.channels.Close()
	main, primary := jointPTY(t, 115200)
	extra, secondary := jointPTY(t, 9600)
	if err := app.Connect(primary); err != nil {
		t.Fatal(err)
	}
	// A PTY cannot be selected by the desktop USB picker. Exercise its real
	// driver with a synthetic, portable label only in the exported metadata.
	format := transport.SerialFormat{Baud: secondary.Baud, DataBits: secondary.DataBits, Parity: secondary.Parity, StopBits: secondary.StopBits}
	serialID, err := app.channels.add(secondary, timeline.ChannelInfo{
		Kind: "serial", Address: "/dev/ttyUSB1", Encoding: secondary.ReceiveEncoding, Serial: format,
	})
	if err != nil {
		t.Fatal(err)
	}
	open := jointOpener(t, &app)
	tcpID, tcp := open("tcp")
	rttID, rtt := open("rtt")
	ids := []uint64{0, serialID, tcpID, rttID}
	type peer interface {
		io.ReadWriter
		SetDeadline(time.Time) error
	}
	peers := []peer{main, extra, tcp, rtt}
	connections := make([]uint64, len(ids))
	waitForJoint(t, "four receivers connected", func() bool {
		for i, id := range ids {
			p, err := app.PollChannels(id, 0, 0)
			if err != nil || p.Primary.Status.ConnectionID == 0 {
				return false
			}
			if id != 0 {
				if p.Secondary == nil || p.Secondary.ConnectionID == 0 {
					return false
				}
				connections[i] = p.Secondary.ConnectionID
			}
		}
		return true
	})
	if _, err := app.AddChannel("tcp", tcp.LocalAddr().String(), "utf-8"); err == nil {
		t.Fatal("accepted a fourth extra channel")
	}
	raw := []string{"HardFault MAIN\n", "HardFault UART\r\n", "HardFault TCP\n", "HardFault RTT\n"}
	for i, p := range peers {
		if err := p.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if n, err := io.WriteString(p, raw[i]); err != nil || n != len(raw[i]) {
			t.Fatal(i, n, err)
		}
	}
	waitForJoint(t, "four captures with identical local IDs", func() bool {
		for _, id := range ids {
			if mark, err := app.ChannelTriggerMark(id); err != nil || mark != 1 {
				return false
			}
		}
		return true
	})
	for i, id := range ids {
		snapshot, err := app.TriggerTimeline(id, 1)
		if err != nil {
			t.Fatal(err)
		}
		got := roundTripJointFile(t, &app, snapshot)
		app.ReleaseTimeline(snapshot.ID)
		if got.Schema != timeline.SchemaV2 || len(got.Sample.Channels) != 4 || len(got.Sample.Order) != 4 ||
			got.Tabs[0].Serial != format || got.Trigger == nil || got.Trigger.Channel != id || got.Trigger.Line.Hex != hex.EncodeToString([]byte(raw[i])) {
			t.Fatal("wrong trigger or lost channel metadata", i, got.Tabs, got.Trigger)
		}
		for j, lane := range got.Sample.Channels {
			if len(lane.Lines) != 1 || lane.Lines[0].Hex != hex.EncodeToString([]byte(raw[j])) || lane.Received[0].IsZero() {
				t.Fatal("misrouted or untimed evidence", i, j)
			}
		}
	}
	for i, id := range ids {
		cmd := fmt.Sprintf("to-%d", i)
		if id == 0 {
			err = app.core.Send(cmd, "ascii", "lf")
		} else {
			err = app.SendChannel(t.Context(), id, connections[i], cmd, "ascii", "lf")
		}
		if err != nil {
			t.Fatal(id, err)
		}
	}
	for i, p := range peers {
		want := fmt.Sprintf("to-%d\n", i)
		buf := make([]byte, len(want))
		if _, err := io.ReadFull(p, buf); err != nil || string(buf) != want {
			t.Fatalf("lane %d: got %q, want %q (%v)", i, buf, want, err)
		}
	}
}
