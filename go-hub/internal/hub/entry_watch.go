package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gofrs/flock"
)

type entryHistory struct {
	Last, Clean int64
	Results     []bool
	Slow        bool
}
type entryState struct {
	Site           string
	Order          []string
	History        map[string]map[string]entryHistory
	Current        string
	Moved, Checked int64
}

func recordEntry(h entryHistory, ok bool, now int64) entryHistory {
	if now-h.Last > 35 {
		h = entryHistory{}
	}
	if now-h.Last < 15 {
		return h
	}
	h.Last = now
	if !ok {
		h.Clean = 0
	} else if h.Clean == 0 {
		h.Clean = now
	}
	h.Results = append(h.Results, ok)
	if len(h.Results) > 10 {
		h.Results = h.Results[1:]
	}
	return h
}

func chooseEntry(s entryState, now int64) (string, string) {
	good, bad, stable := map[string]int{}, map[string]int{}, map[string]int{}
	for _, rows := range s.History {
		for ip, h := range rows {
			if now < h.Last || now-h.Last > 30 || len(h.Results) == 0 {
				continue
			}
			n := len(h.Results)
			failures := 0
			for _, ok := range h.Results {
				if !ok {
					failures++
				}
			}
			if h.Slow || failures >= 4 || n >= 3 && !slices.Contains(h.Results[n-3:], true) {
				bad[ip]++
				continue
			}
			if h.Results[n-1] {
				good[ip]++
				if h.Clean != 0 && now-h.Clean >= 1800 {
					stable[ip]++
				}
			}
		}
	}
	current := s.Current
	if current == "" || bad[current] >= 2 {
		for _, ip := range s.Order {
			if good[ip] >= 2 && bad[ip] < 2 {
				return ip, "first healthy after confirmed failure or bootstrap"
			}
		}
		return "", "no confirmed healthy alternative"
	}
	for _, ip := range s.Order {
		if ip == current {
			break
		}
		if stable[ip] >= 2 && bad[ip] < 2 {
			return ip, "higher priority healthy for thirty minutes"
		}
	}
	if good[current] >= 2 {
		return current, "confirmed current entry"
	}
	return "", "waiting for independent diagnosis"
}

func readEntryPool(ctx context.Context, site string) ([]string, error) {
	p, err := frpDNSPublisherFromEnv(nil)
	if err != nil {
		return nil, err
	}
	helper, ok := p.(frpDNSHelper)
	if !ok || helper.name != site {
		return nil, errors.New("entry DNS helper or site mismatch")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := helper.call(ctx, "read_a_pool", "")
	if err != nil || !r.OK || r.Values == nil {
		return nil, errors.New("entry DNS read failed")
	}
	for _, ip := range r.Values {
		if !validFRPRelayIPv4(ip) {
			return nil, errors.New("invalid entry DNS response")
		}
	}
	return r.Values, nil
}

// EntryTick serializes observation, durable intent and provider readback on the
// same cross-host lock. A nil authorize records a follower's observations only.
func EntryTick(ctx context.Context, dir, site string, order []string, id string, at time.Time, results, slow map[string]bool, voters []string, authorize func(string) error) (err error) {
	if !slices.Contains(voters, id) {
		return errors.New("observer outside roster")
	}
	lock := flock.New(filepath.Join(dir, "watch.lock"))
	ok, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("entry lock unavailable")
	}
	defer lock.Unlock()
	now := at.Unix()
	path := filepath.Join(dir, "watch.json")
	s := entryState{Site: site, Order: order, History: map[string]map[string]entryHistory{}}
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &s); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if s.Site != site || !slices.Equal(s.Order, order) || s.History == nil {
		return errors.New("entry configuration differs from shared state")
	}
	for peer, rows := range s.History {
		fresh := false
		for _, h := range rows {
			if now-h.Last <= 35 {
				fresh = true
			}
		}
		if !fresh || !slices.Contains(voters, peer) {
			delete(s.History, peer)
		}
	}
	if s.History[id] == nil {
		s.History[id] = map[string]entryHistory{}
	}
	for _, ip := range order {
		if v, ok := results[ip]; ok {
			h := recordEntry(s.History[id][ip], v, now)
			h.Slow = slow[ip]
			s.History[id][ip] = h
		}
	}
	if err = saveMeshConfig(path, s); err != nil || authorize == nil {
		return err
	}
	var pool []string
	if s.Current == "" {
		pool, err = readEntryPool(ctx, site)
		if err != nil {
			return err
		}
		for _, ip := range order {
			if slices.Contains(pool, ip) {
				s.Current = ip
				break
			}
		}
		if err = saveMeshConfig(path, s); err != nil {
			return err
		}
	}
	target, reason := chooseEntry(s, now)
	defer func() { log.Printf("entry site=%s target=%s reason=%s error=%v", site, target, reason, err) }()
	if target == "" {
		return nil
	}
	if target != s.Current && s.Moved != 0 && now-s.Moved < 600 {
		reason = "move cooldown"
		return nil
	}
	if target == s.Current && s.Checked != 0 && now-s.Checked < 60 {
		return nil
	}
	if pool == nil {
		pool, err = readEntryPool(ctx, site)
		if err != nil {
			return err
		}
	}
	change := func(action, ip string) error {
		if err := authorize("entry:" + site + ":" + action + ":" + ip + ":" + target); err != nil {
			return err
		}
		state, err := ChangeFRPDNS(ctx, action, ip)
		if err != nil {
			return err
		}
		if state != "done" && state != "already" {
			return fmt.Errorf("entry %s: %s", action, state)
		}
		return nil
	}
	if target != s.Current {
		if err = authorize("entry:" + site + ":select:" + target); err != nil {
			return err
		}
		s.Current = target
		s.Moved = now
		s.Checked = 0
		if err = saveMeshConfig(path, s); err != nil {
			return err
		}
	}
	if !slices.Contains(pool, target) {
		if err = change("append_a", target); err != nil {
			return err
		}
	}
	for _, ip := range order {
		if ip != target && slices.Contains(pool, ip) {
			verified, e := readEntryPool(ctx, site)
			if e != nil {
				return e
			}
			if !slices.Contains(verified, target) {
				return errors.New("entry target not visible")
			}
			if err = change("remove_a", ip); err != nil {
				return err
			}
		}
	}
	s.Checked = now
	return saveMeshConfig(path, s)
}
