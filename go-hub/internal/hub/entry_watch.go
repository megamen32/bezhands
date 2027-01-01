package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

type entryHistory struct {
	Last, Clean int64
	Results     []bool
}
type EntryRows map[string]entryHistory
type EntryDecision struct {
	Current string
	Moved   int64
}
type entryState struct {
	Order   []string
	History map[string]EntryRows
	Current string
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
	h.Results = append(slices.Clone(h.Results), ok)
	if len(h.Results) > 10 {
		h.Results = h.Results[1:]
	}
	return h
}

func chooseEntry(s entryState, now int64, required int) (string, string) {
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
			if failures >= 4 || n >= 3 && !slices.Contains(h.Results[n-3:], true) {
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
	if current == "" || bad[current] >= required {
		for _, ip := range s.Order {
			if good[ip] >= required && bad[ip] < required {
				return ip, "first healthy after confirmed failure or bootstrap"
			}
		}
		return "", "no confirmed healthy alternative"
	}
	for _, ip := range s.Order {
		if ip == current {
			break
		}
		if stable[ip] >= required && bad[ip] < required {
			return ip, "higher priority healthy for thirty minutes"
		}
	}
	if good[current] >= required {
		return current, "confirmed current entry"
	}
	return "", "waiting for independent diagnosis"
}

func entryDNSHelper(site string) (frpDNSHelper, error) {
	p, err := frpDNSPublisherFromEnv(nil)
	if err != nil {
		return frpDNSHelper{}, err
	}
	helper, ok := p.(frpDNSHelper)
	if !ok || helper.name != site {
		return frpDNSHelper{}, errors.New("entry DNS helper or site mismatch")
	}
	return helper, nil
}

func readEntryPool(ctx context.Context, site string) ([]string, error) {
	helper, err := entryDNSHelper(site)
	if err != nil {
		return nil, err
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

func (rows EntryRows) Record(now int64, results map[string]bool) EntryRows {
	next := EntryRows{}
	for ip, ok := range results {
		h := recordEntry(rows[ip], ok, now)
		next[ip] = h
	}
	return next
}

type entryVote struct {
	Site, Source, Action, IP string
	Order                    []string
	Before, After            EntryDecision
}

func (rows EntryRows) Accept(change, site string, order []string, d EntryDecision, now int64) bool {
	var v entryVote
	if json.Unmarshal([]byte(strings.TrimPrefix(change, "entry:")), &v) != nil || v.Site != site || !slices.Equal(v.Order, order) || v.Before != d || !slices.Contains(order, v.After.Current) {
		return false
	}
	if d.Current != "" && v.Source != d.Current || v.Source != "" && !slices.Contains(order, v.Source) {
		return false
	}
	if v.Action == "remove_a" {
		if v.IP == v.After.Current || !slices.Contains(order, v.IP) {
			return false
		}
	} else if v.IP != v.After.Current {
		return false
	}
	if v.Action == "select" {
		if v.Source != v.After.Current {
			if v.After.Moved > now+5 || v.After.Moved < now-30 || d.Moved != 0 && v.After.Moved-d.Moved < 600 {
				return false
			}
		} else if v.After.Moved != d.Moved {
			return false
		}
	} else if v.After != d || (v.Action != "append_a" && v.Action != "remove_a") {
		return false
	}
	// Check the proposed pair. A single observer's other healthy addresses
	// need not have qualified in the aggregate ranking.
	var pair []string
	for _, ip := range order {
		if ip == v.Source || ip == v.After.Current {
			pair = append(pair, ip)
		}
	}
	target, _ := chooseEntry(entryState{pair, map[string]EntryRows{"local": rows}, v.Source}, now, 1)
	return target == v.After.Current
}

func EntryTick(ctx context.Context, site string, order []string, now int64, history map[string]EntryRows, d EntryDecision, last int64, authorize func(string, EntryDecision) error) (int64, error) {
	s := entryState{order, history, d.Current}
	if s.Current != "" && !slices.Contains(order, s.Current) {
		return 0, errors.New("unknown selected entry")
	}
	var err error
	var pool []string
	if s.Current == "" {
		pool, err = readEntryPool(ctx, site)
		if err != nil {
			return 0, err
		}
		for _, ip := range order {
			if slices.Contains(pool, ip) {
				s.Current = ip
				break
			}
		}
	}
	target, reason := chooseEntry(s, now, 2)
	defer func() { log.Printf("entry site=%s target=%s reason=%s error=%v", site, target, reason, err) }()
	if target == "" {
		return last, nil
	}
	if target != s.Current && d.Moved != 0 && now-d.Moved < 600 {
		reason = "move cooldown"
		return last, nil
	}
	if target == s.Current && last != 0 && now-last < 60 {
		return last, nil
	}
	if pool == nil {
		pool, err = readEntryPool(ctx, site)
		if err != nil {
			return 0, err
		}
	}
	vote := func(action, ip string, next EntryDecision) error {
		v := entryVote{site, s.Current, action, ip, order, d, next}
		return authorize("entry:"+string(orderedJSON(v)), next)
	}
	change := func(action, ip string) error {
		if err := vote(action, ip, d); err != nil {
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
	if target != d.Current {
		next := EntryDecision{target, d.Moved}
		if target != s.Current {
			next.Moved = now
		}
		if err = vote("select", target, next); err != nil {
			return 0, err
		}
		d, s.Current = next, target
	}
	if !slices.Contains(pool, target) {
		if err = change("append_a", target); err != nil {
			return 0, err
		}
	}
	for _, ip := range order {
		if ip != target && slices.Contains(pool, ip) {
			verified, e := readEntryPool(ctx, site)
			if e != nil {
				return 0, e
			}
			if !slices.Contains(verified, target) {
				return 0, errors.New("entry target not visible")
			}
			if err = change("remove_a", ip); err != nil {
				return 0, err
			}
		}
	}
	return now, nil
}
