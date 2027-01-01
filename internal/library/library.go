// Package library keeps copies of imported corrections, so that later changes
// to the originals cannot affect the sound.
package library

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"easycamilla/internal/atomicfile"
	"easycamilla/internal/importer"
)

type Version struct {
	Number   int               `json:"number"`
	Kind     importer.Kind     `json:"kind,omitempty"`
	Imported time.Time         `json:"imported"`
	Source   string            `json:"source"`
	File     string            `json:"file"`   // the .yml, relative to the version folder
	Sums     map[string]string `json:"sha256"` // every file of the version
	Rate     int               `json:"rate"`
	Channels int               `json:"channels"`
	// Sides are the names of two text files, left first: the answer of the user
	// about left and right, which counts when filters are made again.
	Sides []string `json:"sides,omitempty"`
	// Rates are the main files for other sample rates than Rate. They are added
	// when they are needed. A text file has its first rate here too.
	Rates map[int]string `json:"rates,omitempty"`
}

// owns reports whether files of the version lie in this folder of it.
func (v Version) owns(folder string) bool {
	for rel := range v.Sums {
		if first, _, _ := strings.Cut(rel, string(filepath.Separator)); first == folder {
			return true
		}
	}
	return false
}

// Converted lists the other rates that WAV filters were converted to.
func (v Version) Converted() []int {
	if v.Kind == importer.Text {
		return nil // made for each rate
	}
	return slices.Sorted(maps.Keys(v.Rates))
}

type Entry struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Current  int       `json:"current"`
	Versions []Version `json:"versions"` // oldest first
}

func (e Entry) version(n int) (Version, error) {
	for _, v := range e.Versions {
		if v.Number == n {
			return v, nil
		}
	}
	return Version{}, fmt.Errorf("%s has no version %d", e.Name, n)
}

type Library struct{ dir string }

func Open(dir string) (*Library, error) {
	return &Library{dir}, os.MkdirAll(dir, 0o755)
}

// locked runs f while no other process changes the library.
func (l *Library) locked(f func() error) error {
	lock, err := os.OpenFile(filepath.Join(l.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return f()
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func (l *Library) read(id string) (Entry, error) {
	var e Entry
	if !validID.MatchString(id) {
		return e, fmt.Errorf("invalid profile id %q", id)
	}
	b, err := os.ReadFile(filepath.Join(l.dir, id, "profile.json"))
	if errors.Is(err, os.ErrNotExist) {
		return e, fmt.Errorf("profile %q not found", id)
	} else if err != nil {
		return e, err
	}
	if err := json.Unmarshal(b, &e); err != nil || e.ID != id {
		return e, fmt.Errorf("profile %q is damaged (%v)", id, err)
	}
	return e, nil
}

func (l *Library) write(e Entry) error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(l.dir, e.ID, "profile.json"), b)
}

// List returns all readable profiles by name. Damaged ones are in the error.
func (l *Library) List() ([]Entry, error) {
	dirs, err := os.ReadDir(l.dir)
	if err != nil {
		return nil, err
	}
	var list []Entry
	var errs []error
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(l.dir, d.Name(), "profile.json")); errors.Is(err, os.ErrNotExist) {
			continue // the rest of an interrupted import
		}
		e, err := l.read(d.Name())
		if err != nil {
			errs = append(errs, err)
			continue
		}
		list = append(list, e)
	}
	slices.SortFunc(list, func(a, b Entry) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return list, errors.Join(errs...)
}

// Find accepts an id or an exact name. It refuses a key that fits two profiles.
func (l *Library) Find(key string) (Entry, error) {
	list, listErr := l.List()
	var byName []Entry
	for _, e := range list {
		if e.ID == key || strings.EqualFold(e.Name, key) {
			byName = append(byName, e)
		}
	}
	switch len(byName) {
	case 1:
		return byName[0], nil
	case 0:
		return Entry{}, errors.Join(fmt.Errorf("profile %q not found", key), listErr)
	}
	return Entry{}, fmt.Errorf("%q fits %d profiles, rename one of them", key, len(byName))
}

// Import checks a correction and stores it as a new profile.
func (l *Library) Import(src importer.Source, name string) (e Entry, err error) {
	p, err := read(src)
	if err != nil {
		return e, err
	}
	if name = strings.TrimSpace(name); name == "" {
		name = p.Name
	}
	err = l.locked(func() error {
		base := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
		if base == "" {
			base = "profile"
		}
		e = Entry{ID: base, Name: name}
		used, err := l.usedIDs()
		if err != nil {
			return err
		}
		for n := 2; ; n++ {
			if slices.Contains(used, e.ID) {
				// Saved references to the removed profile must not find this one.
			} else if _, err := os.Lstat(filepath.Join(l.dir, e.ID)); errors.Is(err, os.ErrNotExist) {
				break
			} else if err != nil {
				return err
			}
			e.ID = fmt.Sprintf("%s-%d", base, n)
		}
		if err := os.Mkdir(filepath.Join(l.dir, e.ID), 0o755); err != nil {
			return err
		}
		if err := l.add(&e, p); err != nil {
			return errors.Join(err, os.RemoveAll(filepath.Join(l.dir, e.ID)))
		}
		return nil
	})
	return e, err
}

// Reimport stores a correction as a new version and makes it current.
func (l *Library) Reimport(id string, src importer.Source) (e Entry, err error) {
	p, err := read(src)
	if err != nil {
		return e, err
	}
	err = l.locked(func() error {
		if e, err = l.read(id); err != nil {
			return err
		}
		return l.add(&e, p)
	})
	return e, err
}

// originals is the folder for the files of the user, in a version that has
// files of ours too.
const originals = "original"

// contents are the files of a version, by their name in its folder, and the
// main one. Of a Cavern export, those are the files of the user. For another
// correction we make the .yml and the filters, next to the originals.
func contents(b *importer.Bundle) (files map[string][]byte, main string, err error) {
	files = map[string][]byte{}
	if b.Kind != importer.Cavern {
		for _, o := range b.Originals {
			files[filepath.Join(originals, filepath.FromSlash(o.Name))] = o.Data
		}
		return files, addMade(files, strconv.Itoa(b.Rate), b), nil
	}
	from := filepath.Dir(b.File)
	paths := []string{b.File}
	for _, chain := range b.Channels {
		for _, f := range chain {
			if f.Path != "" {
				paths = append(paths, f.Path)
			}
		}
	}
	for _, path := range paths {
		rel, err := filepath.Rel(from, path)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, "", fmt.Errorf("%s is outside the folder of the export", path)
		}
		if files[rel] != nil {
			continue
		}
		if files[rel], err = os.ReadFile(path); err != nil {
			return nil, "", err
		}
	}
	return files, filepath.Base(b.File), nil
}

// addMade adds the files for one sample rate in a folder, and returns the main one.
func addMade(files map[string][]byte, dir string, b *importer.Bundle) string {
	for name, data := range b.Made() {
		files[filepath.Join(dir, name)] = data
	}
	return filepath.Join(dir, importer.MadeFile)
}

// add stores a correction in a new version folder, and verifies the copy.
func (l *Library) add(e *Entry, b *importer.Bundle) error {
	n := 1
	if len(e.Versions) > 0 {
		n = e.Versions[len(e.Versions)-1].Number + 1
	}
	files, main, err := contents(b)
	if err != nil {
		return err
	}
	v := Version{Number: n, Kind: b.Kind, Imported: time.Now().Round(time.Second), Source: b.File, File: main, Sums: map[string]string{}}
	dir := filepath.Join(l.dir, e.ID, fmt.Sprintf("v%d", n))
	// A folder without an entry in profile.json is the rest of a failed import.
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	for rel, data := range files {
		to := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := atomicfile.Write(to, data); err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		v.Sums[rel] = hex.EncodeToString(sum[:])
	}
	// Read the copy: the original may have changed since it was checked.
	q, err := importer.Load(filepath.Join(dir, v.File))
	if err != nil {
		return err
	}
	if err := own(q, dir, v); err != nil {
		return err
	}
	v.Rate, v.Channels = q.Rate, len(q.Channels)
	if b.Kind == importer.Text {
		v.Sides, v.Rates = b.Sides, map[int]string{v.Rate: v.File}
	}
	next := *e
	next.Versions = append(slices.Clone(e.Versions), v)
	next.Current = n
	if err := l.write(next); err != nil {
		return err
	}
	*e = next
	return nil
}

// own checks that a profile only uses files of its version.
func own(p *importer.Profile, dir string, v Version) error {
	for _, chain := range p.Channels {
		for _, f := range chain {
			if rel, err := filepath.Rel(dir, f.Path); f.Path != "" && (err != nil || v.Sums[rel] == "") {
				return fmt.Errorf("the export refers to %s by its full path, only names relative to the .yml file are supported", f.Path)
			}
		}
	}
	return nil
}

func (l *Library) usedFile() string { return filepath.Join(l.dir, ".removed.json") }

// usedIDs are the ids of removed profiles.
func (l *Library) usedIDs() (ids []string, err error) {
	b, err := os.ReadFile(l.usedFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return ids, json.Unmarshal(b, &ids)
}

// Load verifies the checksums of a version and reads it, at the sample rate of
// its import. Version 0 is the current one.
func (l *Library) Load(id string, version int) (*importer.Profile, Entry, error) {
	return l.LoadAt(id, version, 0)
}

// LoadAt is Load for a sample rate. If this rate is new, the filters for it are
// made here: a text file gives new ones, and WAV filters are converted. At the
// rate of its import, a version is always as it was stored.
func (l *Library) LoadAt(id string, version, rate int) (*importer.Profile, Entry, error) {
	e, err := l.read(id)
	if err != nil {
		return nil, e, err
	}
	if version == 0 {
		version = e.Current
	}
	v, err := e.version(version)
	if err != nil {
		return nil, e, err
	}
	dir := l.versionDir(id, version)
	if err := verify(dir, v); err != nil {
		return nil, e, err
	}
	main := v.File
	if rate != 0 && rate != v.Rate {
		if v.Rates[rate] == "" {
			if e, v, err = l.makeRate(id, v, rate); err != nil {
				return nil, e, err
			}
			if err := verify(dir, v); err != nil {
				return nil, e, err
			}
		}
		main = v.Rates[rate]
	}
	p, err := importer.Load(filepath.Join(dir, main))
	if err != nil {
		return nil, e, err
	}
	if err := own(p, dir, v); err != nil {
		return nil, e, err
	}
	p.Name = e.Name
	return p, e, nil
}

func (l *Library) versionDir(id string, version int) string {
	return filepath.Join(l.dir, id, fmt.Sprintf("v%d", version))
}

// verify compares the files of a version with their checksums.
func verify(dir string, v Version) error {
	for rel, want := range v.Sums {
		b, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			return err
		}
		if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != want {
			return fmt.Errorf("%s has changed since it was imported, import it again", filepath.Join(dir, rel))
		}
	}
	return nil
}

// makeRate adds the filters for a sample rate to a version. Either all of it is
// there afterwards, or nothing has changed.
func (l *Library) makeRate(id string, old Version, rate int) (e Entry, v Version, err error) {
	dir := l.versionDir(id, old.Number)
	// This takes the time, so it is not under the lock.
	b := &importer.Bundle{}
	if old.Kind == importer.Text {
		files := []string{filepath.Join(dir, originals, filepath.Base(old.Source))}
		if len(old.Sides) == 2 {
			files = []string{filepath.Join(dir, originals, old.Sides[0]), filepath.Join(dir, originals, old.Sides[1])}
		}
		b, err = importer.Remake(files, rate)
	} else if b.Profile, err = importer.Load(filepath.Join(dir, old.File)); err == nil {
		b.Profile, err = importer.Convert(b.Profile, rate)
	}
	if err != nil {
		return e, v, fmt.Errorf("these filters cannot be made for %g kHz: %w", float64(rate)/1000, err)
	}
	// The files of a Cavern export lie next to this folder, and can have any name.
	folder := strconv.Itoa(rate)
	if old.Kind == importer.Cavern {
		folder = "converted-" + folder
	}
	for name, n := folder, 2; old.owns(folder); n++ {
		folder = fmt.Sprintf("%s-%d", name, n)
	}
	files := map[string][]byte{}
	main := addMade(files, folder, b)
	err = l.locked(func() error {
		if e, err = l.read(id); err != nil {
			return err
		}
		i := slices.IndexFunc(e.Versions, func(x Version) bool { return x.Number == old.Number })
		if i < 0 {
			return fmt.Errorf("%s has no version %d any more", e.Name, old.Number)
		}
		if v = e.Versions[i]; v.Rates[rate] != "" {
			return nil // another process was first
		}
		to := filepath.Join(dir, filepath.Dir(main))
		// Without an entry in profile.json, these are the rest of a crash.
		rest, _ := filepath.Glob(filepath.Join(dir, ".new-*"))
		rest = slices.DeleteFunc(rest, func(path string) bool { return v.owns(filepath.Base(path)) })
		if v.owns(folder) {
			return fmt.Errorf("%s has changed meanwhile, try again", e.Name)
		}
		for _, path := range append(rest, to) {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
		temp, err := os.MkdirTemp(dir, ".new-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temp) // no effect after the rename
		v.Sums, v.Rates = maps.Clone(v.Sums), maps.Clone(v.Rates)
		for rel, data := range files {
			if err := atomicfile.Write(filepath.Join(temp, filepath.Base(rel)), data); err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			v.Sums[rel] = hex.EncodeToString(sum[:])
		}
		if err := errors.Join(os.Chmod(temp, 0o755), os.Rename(temp, to)); err != nil {
			return err
		}
		if v.Rates == nil {
			v.Rates = map[int]string{}
		}
		v.Rates[rate] = main
		e.Versions[i] = v
		if err := l.write(e); err != nil {
			return errors.Join(err, os.RemoveAll(to))
		}
		return nil
	})
	return e, v, err
}

// Use makes another version current.
func (l *Library) Use(id string, version int) (e Entry, err error) {
	err = l.locked(func() error {
		if e, err = l.read(id); err != nil {
			return err
		}
		if _, err := e.version(version); err != nil {
			return err
		}
		e.Current = version
		return l.write(e)
	})
	return e, err
}

func (l *Library) Rename(id, name string) error {
	if name = strings.TrimSpace(name); name == "" {
		return errors.New("the name is empty")
	}
	return l.locked(func() error {
		e, err := l.read(id)
		if err != nil {
			return err
		}
		e.Name = name
		return l.write(e)
	})
}

// Remove deletes the copies of a profile. The original export is not touched.
func (l *Library) Remove(id string) error {
	return l.locked(func() error {
		if !validID.MatchString(id) {
			return fmt.Errorf("invalid profile id %q", id)
		}
		used, err := l.usedIDs()
		if err != nil {
			return err
		}
		b, err := json.Marshal(append(used, id))
		if err != nil {
			return err
		}
		if err := atomicfile.Write(l.usedFile(), b); err != nil {
			return err
		}
		return os.RemoveAll(filepath.Join(l.dir, id))
	})
}

// read opens a correction. What is not clear is never stored.
func read(src importer.Source) (*importer.Bundle, error) {
	b, err := importer.Open(src)
	if err == nil && b.Ask {
		err = importer.ErrSides
	} else if err == nil && b.AskBoth {
		err = importer.ErrBoth
	}
	return b, err
}
