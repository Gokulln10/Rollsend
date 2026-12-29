package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A sample is a lookup hint only. Neither this index nor a filename can
// authorize a skip. check always verifies the recorded file's full SHA-256.
type quickIndex struct {
	known       map[string]bool
	legacySizes map[int64]bool
}

func quickKey(m media) string {
	return fmt.Sprintf("q-%s-%d", m.Sample, m.Size)
}

func legacyPart(m media) string {
	return filepath.Join(stateDir, fmt.Sprintf("%s-%d.part", m.Hash, m.Size))
}

// Load filenames once per destination. A marker links a sample to a .name
// record. For older backups with no markers, only files of a matching size
// need the original full-hash lookup. Confirming them adds markers lazily.
func loadIndex(root *os.Root) (*quickIndex, error) {
	dir, err := root.Open(stateDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	q := &quickIndex{known: make(map[string]bool), legacySizes: make(map[int64]bool)}
	indexed := make(map[string]bool)
	for _, name := range names {
		if strings.HasSuffix(name, ".hint") {
			hash, key, ok := strings.Cut(strings.TrimSuffix(name, ".hint"), "-")
			if ok && digest.MatchString(hash) && strings.HasPrefix(key, "q-") {
				indexed[hash] = true
				q.known[key] = true
			}
		} else if strings.HasSuffix(name, ".part") {
			hash, value, ok := strings.Cut(strings.TrimSuffix(name, ".part"), "-")
			if size, err := strconv.ParseInt(value, 10, 64); ok && digest.MatchString(hash) && err == nil {
				q.legacySizes[size] = true
			}
		}
	}
	for _, name := range names {
		hash, ok := strings.CutSuffix(name, ".name")
		if !ok || indexed[hash] || !digest.MatchString(hash) {
			continue
		}
		path, err := root.ReadFile(filepath.Join(stateDir, name))
		if err == nil && savedPath(string(path)) {
			if stat, err := root.Stat(filepath.FromSlash(string(path))); err == nil {
				q.legacySizes[stat.Size()] = true
			}
		}
	}
	return q, nil
}

func (s *receiver) remember(root *os.Root, m media) {
	if m.Sample == "" {
		if s.index != nil {
			s.index.legacySizes[m.Size] = true
		}
		return
	}
	key := quickKey(m)
	if s.index != nil {
		s.index.known[key] = true
	}
	marker := filepath.Join(stateDir, m.Hash+"-"+key+".hint")
	// A hint is optional. A later start can use the legacy size lookup.
	if _, err := root.Stat(marker); os.IsNotExist(err) {
		if err := root.WriteFile(marker, nil, 0600); err != nil {
			fmt.Printf("Could not cache duplicate hint: %v\n", err)
		}
	}
}

func (s *receiver) lookup(root *os.Root, m media, part string) (reply, error) {
	if m.Hash != "" {
		if m.Sample != "" && (s.index == nil || s.index.legacySizes[m.Size]) {
			// Legacy partials are keyed by the full digest. Only migrate one
			// after the phone has supplied exactly that digest.
			legacy := legacyPart(m)
			if _, err := root.Stat(part); os.IsNotExist(err) && s.active[legacy] == nil {
				if _, err := root.Stat(legacy); err == nil {
					if err := root.Rename(legacy, part); err != nil {
						return reply{}, err
					}
				}
			}
		}
		return check(root, m, part)
	}
	var err error
	if s.index == nil {
		s.index, err = loadIndex(root)
		if err != nil {
			return reply{}, err
		}
	}
	if s.index.known[quickKey(m)] || s.index.legacySizes[m.Size] {
		return reply{Status: "candidate"}, nil
	}
	info, err := root.Stat(part)
	if os.IsNotExist(err) {
		return reply{Status: "upload"}, nil
	}
	if err != nil {
		return reply{}, err
	}
	if info.Size() >= m.Size {
		// The bytes arrived but the browser may have lost the connection
		// before the final checksum. Verify in place without retransmission.
		return reply{Status: "candidate"}, nil
	}
	return reply{Status: "upload", Offset: info.Size()}, nil
}
