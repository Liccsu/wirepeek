package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/selectedfile"
	"github.com/Liccsu/wirepeek/internal/stream"
)

type targetReport struct {
	Outcome       string `json:"outcome"`
	Snapshot      string `json:"snapshotSha256"`
	RX            string `json:"rxSha256"`
	Firmware      string `json:"firmwareSha256"`
	Device        string `json:"deviceIdComparison"`
	Build         string `json:"buildIdComparison"`
	Bytes         string `json:"rxComparison"`
	Complete      bool   `json:"windowComplete"`
	Authenticated bool   `json:"authenticated"`
}

func checkTarget(ctx context.Context, file, rx, image, device string) (targetReport, error) {
	var r targetReport
	c, digest, err := readSnapshot(ctx, file)
	if err != nil {
		return r, err
	}
	raw, err := selectedfile.Read(ctx, rx, 1, stream.MaxSnapshotBytes, errors.New("请选择不超过 16 MiB 的 RX 普通文件"))
	if err != nil {
		return r, err
	}
	id, err := firmware.FileIdentity(ctx, image)
	if err != nil {
		return r, err
	}
	r.Snapshot, r.Firmware = digest, id.SHA256
	r.RX = fmt.Sprintf("%x", sha256.Sum256(raw))
	r.Device = relation(c.TriggerDeviceID(), strings.ToLower(device))
	r.Build = relation(c.TriggerBuildID(), id.BuildID)
	r.Complete = c.CompleteSnapshotWindow()
	r.Bytes = "equal"
	// DecodeSnapshot already checked every HEX field. Compare all bytes
	// from offset zero, never search a larger recording for a plausible hit.
	var buf [stream.MaxLineBytes]byte
	for _, line := range c.Lines {
		if err := ctx.Err(); err != nil {
			return targetReport{}, err
		}
		n, err := hex.Decode(buf[:], []byte(line.Hex))
		if err != nil || !bytes.HasPrefix(raw, buf[:n]) {
			r.Bytes = "different"
		} else {
			raw = raw[n:]
		}
	}
	if len(raw) != 0 {
		r.Bytes = "different"
	}
	switch {
	case r.Bytes == "different" || r.Device == "different" || r.Build == "different":
		r.Outcome = "conflict"
	case !r.Complete || r.Device == "unknown" || r.Build == "unknown":
		r.Outcome = "insufficient"
	default:
		r.Outcome = "consistent"
	}
	return r, ctx.Err()
}

func runTarget(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("check-target", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var device string
	flags.Func("device-id", "", func(value string) error {
		if device != "" || len(value) < 8 || len(value) > 128 || strings.Trim(value, "0") == "" {
			return errors.New("需要一个设备标识")
		}
		if _, err := hex.DecodeString(value); err != nil {
			return err
		}
		device = value
		return nil
	})
	if flags.Parse(args) != nil || flags.NArg() != 3 || device == "" {
		return errors.New("用法 faultdiff check-target -device-id 01234567 -- snapshot.json rx.raw firmware.elf")
	}
	r, err := checkTarget(ctx, flags.Arg(0), flags.Arg(1), flags.Arg(2), device)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(r); err != nil {
		return err
	}
	if r.Outcome != "consistent" {
		return errors.New("目标证据存在冲突或不足")
	}
	return nil
}
