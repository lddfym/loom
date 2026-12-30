package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	api "loom/internal/api/storage"
)

type stream struct {
	group     string
	rows      map[uint64]api.Record
	max, last uint64
	touched   time.Time
}

func (s *stream) complete() any {
	if uint64(len(s.rows)) < max(s.last, s.max) {
		return false
	}
	if s.last == 0 {
		return nil
	}
	return true
}

type group struct {
	created time.Time
	files   []string
	bytes   int64
}
type records struct {
	dir         string
	groups      map[string]*group
	streams     map[string]*stream
	expired     map[string]bool
	used, quota int64
}

func (r *records) load() error {
	r.groups = map[string]*group{}
	r.streams = map[string]*stream{}
	r.expired = map[string]bool{}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return err
	}
	// A tombstone is committed before unlinking its batches.
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".gone" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.dir, e.Name()))
		if err != nil {
			return err
		}
		var ids []string
		if err = json.Unmarshal(data, &ids); err != nil {
			return err
		}
		for _, id := range ids {
			r.expired[id] = true
		}
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".batch" {
			continue
		}
		path := filepath.Join(r.dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var b api.Batch
		if err = json.Unmarshal(data, &b); err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if r.expired[first(b)] {
			if err = os.Remove(path); err != nil {
				return err
			}
			continue
		}
		r.apply(b, path, info.Size(), info.ModTime())
	}
	return nil
}
func first(b api.Batch) string {
	if len(b.Records) > 0 {
		return b.Records[0].ID.StreamID
	}
	return b.Last[0].StreamID
}
func (r *records) apply(b api.Batch, path string, size int64, at time.Time) {
	g := r.groups[b.Group]
	if g == nil {
		g = &group{created: b.Created}
		r.groups[b.Group] = g
	}
	g.files = append(g.files, path)
	g.bytes += size
	r.used += size
	get := func(id string) *stream {
		s := r.streams[id]
		if s == nil {
			s = &stream{group: b.Group, rows: map[uint64]api.Record{}}
			r.streams[id] = s
		}
		if s.touched.Before(at) {
			s.touched = at
		}
		return s
	}
	for _, row := range b.Records {
		s := get(row.ID.StreamID)
		s.rows[row.ID.Seq] = row
		s.max = max(s.max, row.ID.Seq)
	}
	for _, last := range b.Last {
		get(last.StreamID).last = last.Seq
	}
}
func (r *records) makeSpace(need int64, keep string) error {
	if need > r.quota {
		return errors.New("batch too large")
	}
	if r.used+need <= r.quota {
		return nil
	}
	for r.used+need > r.quota*8/10 {
		var oldest string
	outer:
		for name, g := range r.groups {
			if name == keep || oldest != "" && !g.created.Before(r.groups[oldest].created) {
				continue
			}
			for _, s := range r.streams {
				if s.group == name && s.complete() != true && time.Since(s.touched) < time.Hour {
					continue outer
				}
			}
			oldest = name
		}
		if oldest == "" {
			break
		}
		var ids []string
		for id, s := range r.streams {
			if s.group == oldest {
				ids = append(ids, id)
			}
		}
		data, _ := json.Marshal(ids)
		if _, err := commit(r.dir, ".gone", data); err != nil {
			return err
		}
		g := r.groups[oldest]
		for _, id := range ids {
			delete(r.streams, id)
			r.expired[id] = true
		}
		delete(r.groups, oldest)
		for _, p := range g.files {
			if err := os.Remove(p); err != nil {
				return err
			}
		}
		r.used -= g.bytes
	}
	if r.used+need > r.quota {
		return errors.New("active records exceed quota")
	}
	return nil
}

// Validate the whole batch before committing a single immutable file.
func (r *records) append(b api.Batch) (int, any) {
	if b.Group == "" || b.Created.IsZero() || len(b.Records)+len(b.Last) == 0 {
		return 400, nil
	}
	if g := r.groups[b.Group]; g != nil && !g.created.Equal(b.Created) {
		return 409, nil
	}
	fresh := api.Batch{Group: b.Group, Created: b.Created}
	last := map[string]uint64{}
	highest := map[string]uint64{}
	seen := map[api.RecordID]api.Record{}
	var accepted []api.RecordID
	for _, row := range b.Records {
		id := row.ID
		if id.StreamID == "" || id.Seq == 0 || row.ObservedAt.IsZero() || row.Direction != "input" && row.Direction != "output" || len(row.Data) == 0 || len(row.Meta) == 0 {
			return 400, nil
		}
		accepted = append(accepted, id)
		highest[id.StreamID] = max(highest[id.StreamID], id.Seq)
		prev, ok := seen[id]
		if s := r.streams[id.StreamID]; !ok && s != nil {
			prev, ok = s.rows[id.Seq]
		}
		if ok {
			a, _ := json.Marshal(prev)
			c, _ := json.Marshal(row)
			if !bytes.Equal(a, c) {
				return 409, nil
			}
			continue
		}
		seen[id] = row
		fresh.Records = append(fresh.Records, row)
	}
	for _, id := range b.Last {
		if id.StreamID == "" || id.Seq == 0 || last[id.StreamID] != 0 {
			return 400, nil
		}
		last[id.StreamID] = id.Seq
		highest[id.StreamID] = max(highest[id.StreamID], id.Seq)
		if s := r.streams[id.StreamID]; s == nil || s.last == 0 {
			fresh.Last = append(fresh.Last, id)
		}
	}
	for id, n := range highest {
		if r.expired[id] {
			return 410, nil
		}
		end := last[id]
		if s := r.streams[id]; s != nil {
			if s.group != b.Group || s.last != 0 && end != 0 && s.last != end {
				return 409, nil
			}
			end = max(end, s.last)
			n = max(n, s.max)
		}
		if end != 0 && n > end {
			return 409, nil
		}
	}
	if len(fresh.Last)+len(fresh.Records) > 0 {
		data, err := json.Marshal(fresh)
		if err != nil {
			return 400, nil
		}
		if err = r.makeSpace(int64(len(data)), b.Group); err != nil {
			return 507, nil
		}
		path, err := commit(r.dir, ".batch", data)
		if err != nil {
			return 500, nil
		}
		r.apply(fresh, path, int64(len(data)), time.Now())
	}
	complete := map[string]any{}
	for id := range highest {
		s := r.streams[id]
		s.touched = time.Now()
		complete[id] = s.complete()
	}
	return 200, map[string]any{"accepted_ids": accepted, "complete": complete}
}
func (r *records) query(req *http.Request) (int, any) {
	q := req.URL.Query()
	id := q.Get("stream")
	var key api.RecordID
	if v := req.PathValue("id"); v != "" {
		if key.UnmarshalText([]byte(v)) != nil {
			return 400, nil
		}
		id = key.StreamID
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			return 400, nil
		}
		limit = n
	}
	if name := q.Get("group"); name != "" && id == "" {
		ids := []string{}
		for k, s := range r.streams {
			if s.group == name && k > q.Get("after") {
				ids = append(ids, k)
			}
		}
		slices.Sort(ids)
		next := ""
		if len(ids) > limit {
			ids = ids[:limit]
			next = ids[limit-1]
		}
		return 200, map[string]any{"streams": ids, "next_after": next}
	}
	if r.expired[id] {
		return 410, nil
	}
	s := r.streams[id]
	if s == nil {
		return 404, nil
	}
	if key.Seq > 0 {
		if row, ok := s.rows[key.Seq]; ok {
			return 200, row
		}
		return 404, nil
	}
	var after uint64
	if v := q.Get("after"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return 400, nil
		}
		after = n
	}
	var numbers []uint64
	for n := range s.rows {
		if n > after {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	rows := []api.Record{}
	next := ""
	for i, n := range numbers {
		if i == limit {
			next = fmt.Sprint(numbers[i-1])
			break
		}
		rows = append(rows, s.rows[n])
	}
	var end any
	if s.last != 0 {
		end = api.RecordID{StreamID: id, Seq: s.last}
	}
	return 200, map[string]any{"records": rows, "next_after": next, "last_id": end, "complete": s.complete()}
}
