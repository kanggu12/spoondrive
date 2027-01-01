package drive

import "path"

// States of a file whose last change is on SharePoint. All of it is on this computer, or a part, or nothing.
const (
	Whole  = "here"
	Partly = "part"
	Online = "online"
)

// Present says for each of these files whether it opens without a connection, and for what has not reached the server yet how that is. It asks nobody.
func (d *Drive) Present(paths []string) []string {
	changes := map[string]string{}
	for _, c := range d.Changes() {
		changes[c.Path] = c.State
	}
	// Files come in the order of an answer, and many of them from the same folders.
	from := map[string]*folder{}
	states := make([]string, len(paths))
	for i, p := range paths {
		if states[i] = changes[p]; states[i] != "" {
			continue
		}
		e, known := d.Here(p)
		if !known {
			// Since the start nobody has looked into that folder, and its listing can be on the disk.
			f, was := from[parent(p)]
			if !was {
				if f = d.copied(parent(p)); f == nil {
					if is, kept := d.blocks.stock.Load().holds(parent(p)); kept {
						// What is here of a folder that is kept as a whole.
						f = &folder{}
						f.fill(is.All)
					}
				}
				from[parent(p)] = f
			}
			if f != nil {
				e, known = f.byName[path.Base(p)]
			}
		}
		// Without its listing nothing of a file can be found, whatever is there.
		switch states[i] = Online; {
		case known && e.draft != nil:
			// What went to the server a moment ago is still here as it was saved.
			states[i] = Whole
		case known:
			states[i] = d.blocks.holds(p, e)
		}
	}
	return states
}

// holds says how much of a version of a file is on this computer.
func (b *blocks) holds(p string, e Entry) string {
	stock := b.stock.Load()
	has := func(k blockKey) bool {
		return stock != nil && stock.copies.Has(stock.name(k)) || k.etag != "" && b.copies.Has(b.name(k))
	}
	some, all := false, true
	for i := int64(0); i*blockSize < e.Size; i++ {
		if has(b.key(p, e, i)) {
			some = true
		} else {
			all = false
		}
		if some && !all {
			return Partly
		}
	}
	if all {
		return Whole
	}
	return Online
}
