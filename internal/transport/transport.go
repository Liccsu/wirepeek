package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
	"go.bug.st/serial"
)

type Config struct {
	ReceiveEncoding    string        `json:"receiveEncoding,omitempty"`
	SerialBinding      SerialBinding `json:"serialBinding,omitempty"`
	TimedCapture       bool          `json:"timedCapture,omitempty"`
	Kind               string        `json:"kind"`
	Address            string        `json:"address"`
	Port               string        `json:"port"`
	Baud               int           `json:"baud"`
	DataBits           int           `json:"dataBits"`
	Parity             string        `json:"parity"`
	StopBits           string        `json:"stopBits"`
	DTR                bool          `json:"dtr"`
	RTS                bool          `json:"rts"`
	Reconnect          bool          `json:"reconnect"`
	ReconnectMS        int           `json:"reconnectMs"`
	KeepAliveSeconds   int           `json:"keepAliveSeconds"`
	IdleTimeoutSeconds int           `json:"idleTimeoutSeconds"`
	RTT                RTTConfig     `json:"rtt"`
}
type Status struct {
	SourceID        uint64 `json:"-"` // Desktop poll identity, including idle transitions.
	ReceiveEncoding string `json:"receiveEncoding,omitempty"`
	SessionID       uint64 `json:"-"` // One manual open or import, including retries.
	LocalSession    bool   `json:"-"` // Opened by the desktop form, including automatic retries.
	ConnectionID    uint64 `json:"-"` // Desktop write guard, local to this process.
	CanResume       bool   `json:"canResume,omitempty"`
	ReleasedAtMS    int64  `json:"releasedAtMs,omitempty"`
	ResumedAtMS     int64  `json:"resumedAtMs,omitempty"`
	FirstRXAtMS     int64  `json:"firstRxAtMs,omitempty"`
	State           string `json:"state"`
	Endpoint        string `json:"endpoint"`
	Error           string `json:"error"`
	Target          string `json:"target"`
	TargetReset     bool   `json:"-"`
	At              string `json:"at"`
	Peer            string `json:"peer,omitempty"`
	Source          string `json:"source,omitempty"`
	RetryAt         int64  `json:"retryAt,omitempty"`
	FileSize        int64  `json:"fileSize,omitempty"`
	FileRead        int64  `json:"fileRead,omitempty"`
	IndexState      string `json:"indexState,omitempty"`

	// Only set on a local open that stopped before attaching to the target.
	JLinkRetryConfirmation bool   `json:"jlinkRetryConfirmation,omitempty"`
	JLinkRetryLibrary      string `json:"-"`
	JLinkRetryManual       bool   `json:"jlinkRetryManual,omitempty"`
}
type Link interface{ io.ReadWriteCloser }
type OpenFunc func(context.Context, Config, func(Status)) (Link, error)

func (c Config) Validate() error {
	if _, err := stream.NewTextCodec(c.ReceiveEncoding); err != nil {
		return err
	}
	if c.SerialBinding != "" && (c.Kind != "serial" || !c.SerialBinding.valid()) {
		return ErrSerialIdentity
	}
	if c.ReconnectMS < 100 || c.ReconnectMS > 60000 {
		return fmt.Errorf("reconnect interval must be 100..60000 ms")
	}
	if c.KeepAliveSeconds < 0 || c.KeepAliveSeconds > 3600 || c.IdleTimeoutSeconds < 0 || c.IdleTimeoutSeconds > 86400 {
		return fmt.Errorf("invalid keepalive / idle timeout")
	}
	switch c.Kind {
	case "tcp-client", "tcp-server", "rtt":
		if c.Kind == "rtt" && c.RTT.Backend == RTTBackendNative && (c.Address != "" || c.KeepAliveSeconds != 0) {
			return fmt.Errorf("J-Link 直连不使用监听地址或 TCP 保活")
		}
		if c.Kind == "rtt" && c.Address == "" && c.RTT.Backend != RTTBackendSocket {
			return c.RTT.validate("127.0.0.1")
		}
		host, port, err := net.SplitHostPort(c.Address)
		if err != nil {
			return fmt.Errorf("host:port required: %w", err)
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 || strings.TrimSpace(host) == "" || strings.ContainsAny(host, " \r\n\t") || strings.HasPrefix(port, "+") {
			return fmt.Errorf("explicit host and port 1..65535 required")
		}
		if c.Kind == "rtt" {
			return c.RTT.validate(host)
		}
	case "serial":
		if strings.TrimSpace(c.Port) == "" || c.Baud < 1 || c.Baud > 12000000 || c.DataBits < 5 || c.DataBits > 8 {
			return fmt.Errorf("serial port, baud 1..12000000 and data bits 5..8 required")
		}
		if _, ok := parities[c.Parity]; !ok {
			return fmt.Errorf("invalid parity %q", c.Parity)
		}
		if _, ok := stops[c.StopBits]; !ok {
			return fmt.Errorf("invalid stop bits %q", c.StopBits)
		}
	default:
		return fmt.Errorf("unknown transport %q", c.Kind)
	}
	return nil
}
func (c Config) Metadata() map[string]string {
	m := map[string]string{"transport": c.Kind, "endpoint": c.Address, "keepalive_seconds": strconv.Itoa(c.KeepAliveSeconds), "idle_timeout_seconds": strconv.Itoa(c.IdleTimeoutSeconds)}
	if c.ReceiveEncoding != "" {
		m["receive_encoding"] = c.ReceiveEncoding
	}
	if c.Kind == "serial" {
		m["endpoint"] = c.Port
		m["baud"] = strconv.Itoa(c.Baud)
		m["framing"] = fmt.Sprintf("%d/%s/%s", c.DataBits, c.Parity, c.StopBits)
		m["dtr"] = strconv.FormatBool(c.DTR)
		m["rts"] = strconv.FormatBool(c.RTS)
	}
	if c.Kind == "rtt" {
		m["backend"] = c.RTT.Backend
		if c.RTT.Backend == RTTBackendSocket {
			return m
		}
		m["channel"] = strconv.Itoa(c.RTT.Channel)
		address, size, _ := c.RTT.searchRange()
		if address != "" {
			m["search_address"] = address
			m["search_size"] = strconv.Itoa(size)
		}
		if c.RTT.Device != "" {
			m["device"] = c.RTT.Device
		}
		if c.RTT.ExactAddress {
			m["exact_address"] = "true"
		}
		if c.RTT.Backend == RTTBackendJLink || c.RTT.Backend == RTTBackendNative {
			m["probe"] = c.RTT.Probe
			m["debug_interface"] = c.RTT.Transport
			m["adapter_speed_khz"] = strconv.Itoa(c.RTT.SpeedKHz)
		} else {
			m["target"] = c.RTT.Target
			m["probe"] = c.RTT.Interface
		}
		m["probe_serial"] = c.RTT.ProbeSerial
		if c.Address == "" {
			m["endpoint"] = "OpenOCD"
			if c.RTT.Backend == RTTBackendJLink || c.RTT.Backend == RTTBackendNative {
				label := map[string]string{"jlink": "J-Link", "stlink": "ST-Link", "cmsis-dap": "CMSIS-DAP"}[c.RTT.Probe]
				m["endpoint"] = label + " · " + strings.ToUpper(c.RTT.Transport)
			}
			if c.RTT.Device != "" {
				m["endpoint"] += " · " + c.RTT.Device
			}
		}
	}
	return m
}

var parities = map[string]serial.Parity{"none": serial.NoParity, "odd": serial.OddParity, "even": serial.EvenParity, "mark": serial.MarkParity, "space": serial.SpaceParity}
var stops = map[string]serial.StopBits{"1": serial.OneStopBit, "1.5": serial.OnePointFiveStopBits, "2": serial.TwoStopBits}

func Ports() ([]string, error) {
	p, err := portNames()
	if err != nil {
		return nil, fmt.Errorf("enumerate serial: %s", Describe(err))
	}
	if p == nil {
		return []string{}, nil
	}
	return p, nil
}

// ErrSerialCleanup signals that a failed setup could not release its resources.
var ErrSerialCleanup = errors.New("串口初始化后清理失败")

// ErrSerialCapacity is reported before trying to acquire the device.
var ErrSerialCapacity = errors.New("串口资源已占满，请等待端口释放")

// ErrSerialOwned stops automatic retries against another live channel.
var ErrSerialOwned = errors.New("串口已由其他通道占用或仍在关闭，请等待释放")

func serialSetupError(cause error, cleanup ...error) error {
	if err := errors.Join(cleanup...); err != nil {
		return errors.Join(cause, ErrSerialCleanup, err)
	}
	return cause
}

func Open(ctx context.Context, c Config, status func(Status)) (Link, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	switch c.Kind {
	case "serial":
		p, err := openCheckedSerial(ctx, c, PortDetails, openSerial)
		if err != nil {
			return nil, err
		}
		return &serialLink{serialPort: p, idle: time.Duration(c.IdleTimeoutSeconds) * time.Second, last: time.Now()}, nil
	case "rtt":
		return openRTT(ctx, c, status)
	case "tcp-server":
		lc := net.ListenConfig{}
		l, err := lc.Listen(ctx, "tcp", c.Address)
		if err != nil {
			return nil, err
		}
		closed := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				if err := l.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
					status(Status{State: "DISCONNECTED", Error: Describe(err)})
				}
			case <-closed:
			}
		}()
		status(Status{State: "LISTENING", Endpoint: l.Addr().String()})
		conn, err := l.Accept()
		close(closed)
		closeErr := l.Close()
		if err != nil {
			return nil, errors.Join(err, ignoreClosed(closeErr))
		}
		if closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			return nil, errors.Join(closeErr, conn.Close())
		}
		return configureTCP(conn, c)
	default:
		return dial(ctx, c)
	}
}

type serialPort interface {
	Link
	SetDTR(bool) error
	SetRTS(bool) error
}

type serialLink struct {
	serialPort
	idle time.Duration
	last time.Time
}

func (p *serialLink) Read(b []byte) (int, error) {
	n, err := p.serialPort.Read(b)
	if p.idle > 0 && err == nil {
		if n > 0 {
			p.last = time.Now()
		} else if time.Since(p.last) >= p.idle {
			return 0, fmt.Errorf("serial RX idle %s: %w", p.idle, syscall.ETIMEDOUT)
		}
	}
	return n, err
}
func ignoreClosed(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
func dial(ctx context.Context, c Config) (Link, error) {
	d := net.Dialer{Timeout: 5 * time.Second, KeepAlive: -1}
	conn, err := d.DialContext(ctx, "tcp", c.Address)
	if err != nil {
		return nil, err
	}
	return configureTCP(conn, c)
}

type tcpLink struct {
	net.Conn
	idle time.Duration
}

func (l *tcpLink) Read(b []byte) (int, error) {
	if l.idle > 0 {
		if err := l.SetReadDeadline(time.Now().Add(l.idle)); err != nil {
			return 0, err
		}
	}
	return l.Conn.Read(b)
}
func (l *tcpLink) Write(b []byte) (int, error) {
	if err := l.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return 0, err
	}
	return l.Conn.Write(b)
}
func configureTCP(conn net.Conn, c Config) (Link, error) {
	tcp := conn.(*net.TCPConn)
	if err := tcp.SetKeepAliveConfig(net.KeepAliveConfig{Enable: c.KeepAliveSeconds > 0, Idle: time.Duration(c.KeepAliveSeconds) * time.Second, Interval: 5 * time.Second, Count: 3}); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return &tcpLink{conn, time.Duration(c.IdleTimeoutSeconds) * time.Second}, nil
}

// Describe preserves platform errno and serial library codes, with repair hints.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	code, hint := "", "检查链路和设备状态"
	var errno syscall.Errno
	if errors.As(err, &errno) {
		code = fmt.Sprintf("OS_ERROR(%d)", uint64(errno))
		if name, help := platformCode(errno); name != "" {
			code = fmt.Sprintf("%s(%d)", name, uint64(errno))
			hint = help
		}
		// Windows socket APIs return WSA codes, distinct from syscall's errno aliases.
		if wsa, ok := map[uint64]string{10048: "EADDRINUSE", 10061: "ECONNREFUSED", 10060: "ETIMEDOUT", 10054: "ECONNRESET", 10053: "ECONNABORTED", 10013: "EACCES", 10051: "ENETUNREACH", 10065: "EHOSTUNREACH"}[uint64(errno)]; ok {
			code = fmt.Sprintf("%s/WSA(%d)", wsa, uint64(errno))
			switch wsa {
			case "EADDRINUSE":
				hint = "更换监听端口或关闭占用进程"
			case "ECONNREFUSED":
				hint = "检查远端地址、端口和服务状态"
			case "ECONNRESET", "ECONNABORTED":
				hint = "连接已重置，检查对端状态后重连"
			case "ETIMEDOUT":
				hint = "检查网络、保活或空闲超时"
			}
		}
		for _, entry := range []struct {
			e          syscall.Errno
			name, help string
		}{
			{syscall.ECONNREFUSED, "ECONNREFUSED", "确认远端服务已启动"},
			{syscall.ECONNRESET, "ECONNRESET", "远端复位或关闭连接"},
			{syscall.ETIMEDOUT, "ETIMEDOUT", "检查网络、保活或空闲超时"},
			{syscall.EADDRINUSE, "EADDRINUSE", "更换监听端口或关闭占用进程"},
			{syscall.EBUSY, "EBUSY", "关闭占用设备的程序"},
			{syscall.EACCES, "EACCES", "检查设备访问权限及占用"},
			{syscall.EPIPE, "EPIPE", "远端已关闭写通道"},
			{syscall.ENOENT, "ENOENT", "检查端口名及设备是否已接入"},
			{syscall.ENODEV, "ENODEV", "设备已移除，重新接入后刷新端口"},
			{syscall.EIO, "EIO", "检查设备和驱动状态"},
			{syscall.ENOTTY, "ENOTTY", "当前端口不支持此操作"},
		} {
			if errno == entry.e {
				code = fmt.Sprintf("%s(%d)", entry.name, uint64(errno))
				hint = entry.help
				break
			}
		}
	}
	var pe *serial.PortError
	if errors.As(err, &pe) {
		code = fmt.Sprintf("SERIAL_CODE(%d)", pe.Code())
		hint = "检查 USB 连接、端口占用及权限"
		switch pe.Code() {
		case serial.PortBusy:
			code = "EBUSY/" + code
		case serial.PermissionDenied:
			code = "EACCES/" + code
		case serial.PortNotFound:
			code = "ENOENT/" + code
			hint = "重新接入设备后刷新串口列表"
		case serial.PortClosed:
			code = "PORT_CLOSED/" + code
			hint = "串口已关闭，检查 USB 连接"
		case serial.InvalidSpeed:
			hint = "检查串口芯片支持的波特率"
		}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() && code == "" {
		code = "ETIMEDOUT"
		hint = "检查网络、保活或空闲超时"
	}
	if code == "" && errors.Is(err, io.EOF) {
		code = "EOF"
		hint = "对端已关闭连接"
		if err == io.EOF {
			return "EOF · " + hint
		}
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s · %s", code, err.Error(), hint))
}
