package stream

import (
	"fmt"
	"strconv"
)

// CortexM4Status is a possible interpretation of one CFSR token using
// ST PM0214 § Configurable fault status register. Never associate a BFAR
// address with it by proximity: logs can interleave different faults.
type CortexM4Status struct {
	Flags        []string `json:"flags"`
	UnknownBits  string   `json:"unknownBits,omitempty"`
	BFARValidBit bool     `json:"bfarValidBit"`
}

func cortexM4Status(hex string) *CortexM4Status {
	v, err := strconv.ParseUint(hex, 0, 32)
	if err != nil {
		return nil
	}
	names := [...]string{
		0: "IACCVIOL", 1: "DACCVIOL", 3: "MUNSTKERR", 4: "MSTKERR", 5: "MLSPERR", 7: "MMARVALID",
		8: "IBUSERR", 9: "PRECISERR", 10: "IMPRECISERR", 11: "UNSTKERR", 12: "STKERR", 13: "LSPERR", 15: "BFARVALID",
		16: "UNDEFINSTR", 17: "INVSTATE", 18: "INVPC", 19: "NOCP", 24: "UNALIGNED", 25: "DIVBYZERO",
	}
	out := &CortexM4Status{Flags: []string{}, BFARValidBit: v&(1<<15) != 0}
	for i, name := range names {
		if name != "" && v&(1<<i) != 0 {
			out.Flags = append(out.Flags, name)
			v &^= 1 << i
		}
	}
	if v != 0 {
		out.UnknownBits = fmt.Sprintf("0x%08X", v)
	}
	return out
}
