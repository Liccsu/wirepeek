package firmware

// DWARF 5 §6.2.4. Decode common directory/file entry formats without
// opening referenced paths or treating file metadata as firmware identity.
const (
	pathField      = 1
	directoryField = 2
	timestampField = 3
	sizeField      = 4
	checksumField  = 5

	formData2    = 0x05
	formData4    = 0x06
	formData8    = 0x07
	formString   = 0x08
	formData1    = 0x0b
	formStrp     = 0x0e
	formUdata    = 0x0f
	formData16   = 0x1e
	formLineStrp = 0x1f
)

func (s *lineScan) path(r *cursor, form uint32) []byte {
	if form == formString {
		return r.str()
	}
	pool := s.lineStrings
	switch form {
	case formStrp:
		pool = s.debugStrings
	case formLineStrp:
	default:
		return nil
	}
	off := r.u32()
	if off >= uint32(len(pool)) {
		return nil
	}
	ref := cursor{b: pool[off:]}
	name := ref.str()
	// Repeated offsets can otherwise amplify a small line table into
	// gigabytes of scanning. Count each use, even for an identical path.
	s.stringBudget -= len(name) + 1
	if ref.bad || s.stringBudget < 0 {
		return nil
	}
	return name
}

func (s *lineScan) entries(r *cursor, files bool) bool {
	type field struct{ kind, form uint32 }
	var columns [5]field
	n := int(r.byte())
	if n > len(columns) {
		return false
	}
	seen := uint32(0)
	for i := range n {
		k, f := r.uleb(), r.uleb()
		if k < 1 || k > 5 || seen&(1<<k) != 0 || !files && k != pathField {
			return false
		}
		seen |= 1 << k
		columns[i] = field{k, f}
	}
	count := r.uleb()
	if r.bad || count > maxFiles || count > 0 && seen&(1<<pathField) == 0 {
		return false
	}
	if !files {
		s.dirs = count
	}
	for i := uint32(0); i < count; i++ {
		if i%128 == 0 && s.ctx.Err() != nil {
			return false
		}
		var name, checksum []byte
		for _, col := range columns[:n] {
			switch col.kind {
			case pathField:
				name = s.path(r, col.form)
				if len(name) == 0 {
					return false
				}
			case directoryField:
				var dir uint32
				switch col.form {
				case formData1:
					dir = uint32(r.byte())
				case formData2:
					dir = uint32(r.u16())
				case formUdata:
					dir = r.uleb()
				default:
					return false
				}
				if dir >= s.dirs {
					return false
				}
			case sizeField, timestampField:
				switch col.form {
				case formUdata:
					r.uleb()
				case formData1:
					r.take(1)
				case formData2:
					r.take(2)
				case formData4:
					r.take(4)
				case formData8:
					r.take(8)
				default:
					return false
				}
			case checksumField:
				if col.form != formData16 {
					return false
				}
				checksum = r.take(16)
			}
			if r.bad {
				return false
			}
		}
		if files {
			s.files = append(s.files, lineFile{name: name, checksum: checksum})
		}
	}
	return true
}
