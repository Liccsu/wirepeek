package transport

import (
	"errors"
	"sync"

	"golang.org/x/sys/unix"
)

// TIOCEXCL is applied after opening. Reserve the character device before
// entering the driver so simultaneous opens (including symlinks) cannot
// configure the same UART twice. A retiring operation holds this reservation
// until the underlying driver has actually finished closing.
var serialOwners sync.Map

type claimedPort struct {
	serialPort
	device uint64
}

func (p *claimedPort) Close() error {
	err := p.serialPort.Close()
	serialOwners.Delete(p.device)
	return err
}

func openSerial(c Config) (serialPort, error) {
	return unixSerialSlots.open(c, func(c Config) (serialPort, error) {
		return claimSerial(c, openNativeSerial)
	})
}

func claimSerial(c Config, open func(Config) (serialPort, error)) (serialPort, error) {
	var before, after unix.Stat_t
	if err := unix.Stat(c.Port, &before); err != nil {
		return nil, err
	}
	if before.Mode&unix.S_IFMT != unix.S_IFCHR {
		return nil, errors.New("串口必须是字符设备")
	}
	if _, busy := serialOwners.LoadOrStore(before.Rdev, struct{}{}); busy {
		return nil, ErrSerialOwned
	}
	port, err := open(c)
	if err != nil {
		serialOwners.Delete(before.Rdev)
		return nil, err
	}
	claimed := &claimedPort{serialPort: port, device: before.Rdev}
	if unix.Stat(c.Port, &after) != nil || before.Dev != after.Dev || before.Ino != after.Ino || before.Rdev != after.Rdev {
		return nil, serialSetupError(ErrSerialIdentity, claimed.Close())
	}
	return claimed, nil
}
