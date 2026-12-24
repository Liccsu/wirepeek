package transport

import (
	"errors"
	"regexp"
)

// SerialFormat contains only shareable line settings. Neither device identity
// nor control-line state belongs in a saved timeline.
type SerialFormat struct {
	Baud     int    `json:"baud"`
	DataBits int    `json:"dataBits"`
	Parity   string `json:"parity"`
	StopBits string `json:"stopBits"`
}

// Both forms must be readable on every platform, including offline on macOS.
// This validates the label and settings, not permission to open the device.
var channelPort = regexp.MustCompile(`^(COM[1-9][0-9]*|/dev/tty(USB|ACM)(0|[1-9][0-9]*))$`)

func (f SerialFormat) ChannelConfig(port, encoding string) (Config, error) {
	if len(port) > 64 || !channelPort.MatchString(port) {
		return Config{}, errors.New("请选择已识别的 USB 串口")
	}
	cfg := Config{Kind: "serial", Port: port, Baud: f.Baud, DataBits: f.DataBits, Parity: f.Parity, StopBits: f.StopBits,
		ReceiveEncoding: encoding, ReconnectMS: 1500}
	return cfg, cfg.Validate()
}
