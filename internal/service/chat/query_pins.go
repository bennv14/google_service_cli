package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	chatapi "google.golang.org/api/chat/v1"

	"github.com/bennv14/google_service_cli/internal/gerr"
)

// PinsQuery configures Engine.Pins.
type PinsQuery struct {
	Spaces           []string
	Limit            int
	AccountIndex     string
	skipThreadTitles bool
}

type pinSpaceFetch struct {
	space *chatapi.Space
	pins  []*chatapi.MessagePin
	err   *SpaceError
}

type pinMsgRef struct {
	spaceIdx int
	msgName  string
}

// Pins reads pinned messages across one or more explicitly identified spaces.
func (e *Engine) Pins(ctx context.Context, q PinsQuery) (Result, error) {
	if len(q.Spaces) == 0 {
		return Result{}, errors.New("at least one space ID is required")
	}

	seenSpaces := make(map[string]bool, len(q.Spaces))
	spaceNames := make([]string, 0, len(q.Spaces))
	for _, raw := range q.Spaces {
		name, err := qualifySpaceID(raw)
		if err != nil {
			return Result{}, err
		}
		if seenSpaces[name] {
			continue
		}
		seenSpaces[name] = true
		spaceNames = append(spaceNames, name)
	}

	fetched := e.fetchSpacesAndPins(ctx, spaceNames)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}

	healthy := make([]pinSpaceFetch, 0, len(fetched))
	var spaceErrs []SpaceError
	for _, f := range fetched {
		if f.err != nil {
			spaceErrs = append(spaceErrs, *f.err)
			continue
		}
		healthy = append(healthy, f)
	}

	if len(spaceNames) == 1 && len(spaceErrs) == 1 {
		return Result{}, spaceErrs[0].Err
	}
	if len(spaceNames) > 1 && len(healthy) == 0 {
		var b strings.Builder
		b.WriteString("all spaces failed:")
		for _, se := range spaceErrs {
			fmt.Fprintf(&b, "\n  %s: %v", se.SpaceID, gerr.Friendly(se.Err))
		}
		return Result{}, errors.New(b.String())
	}

	var refs []pinMsgRef
	for i, h := range healthy {
		seenMsg := make(map[string]bool, len(h.pins))
		for _, p := range h.pins {
			if p == nil || p.Message == "" || seenMsg[p.Message] {
				continue
			}
			seenMsg[p.Message] = true
			refs = append(refs, pinMsgRef{spaceIdx: i, msgName: p.Message})
		}
	}

	var meID string
	if len(refs) > 0 {
		healthySpaces := make([]*chatapi.Space, 0, len(healthy))
		for _, h := range healthy {
			healthySpaces = append(healthySpaces, h.space)
		}
		if id, err := e.userIDFromSpaces(ctx, healthySpaces); err == nil {
			meID = id
		}
	}

	scans := make([]spaceScan, len(healthy))
	for i, h := range healthy {
		scans[i] = spaceScan{space: h.space}
	}

	if len(refs) > 0 {
		rawMsgs, failures := e.hydratePinnedMessages(ctx, refs)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if failures > 0 {
			e.warn(plural(failures, "pinned message", "pinned messages") + ": could not be read")
		}
		for i, m := range rawMsgs {
			if m == nil {
				continue
			}
			mi, ok := messageInfo(m, time.Time{}, false, meID)
			if !ok {
				continue
			}
			scans[refs[i].spaceIdx].msgs = append(scans[refs[i].spaceIdx].msgs, mi)
		}
	}

	scans = applyLimit(scans, q.Limit)
	e.resolveNames(ctx, scans)
	groups := group(scans, Query{AccountIndex: q.AccountIndex}, time.Time{}, e.dir)
	if !q.skipThreadTitles {
		e.resolveThreadTitles(ctx, groups)
	}
	e.saveNames()

	res := Result{
		Spaces:   groups,
		Errors:   spaceErrs,
		Warnings: e.warnings(),
		Summary:  Summary{Spaces: len(healthy), Pinned: true},
	}
	for _, g := range groups {
		res.Summary.Threads += len(g.Threads)
		for _, tg := range g.Threads {
			res.Summary.Messages += len(tg.Messages)
		}
	}
	return res, nil
}

func (e *Engine) fetchSpacesAndPins(ctx context.Context, spaceNames []string) []pinSpaceFetch {
	fetched := make([]pinSpaceFetch, len(spaceNames))
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrentSpaces)

launch:
	for i, name := range spaceNames {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			for j := i; j < len(spaceNames); j++ {
				fetched[j].err = &SpaceError{SpaceID: spaceNames[j], Err: ctx.Err()}
			}
			break launch
		}
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			defer func() { <-sem }()

			sp, err := e.api.GetSpace(ctx, name)
			if err != nil {
				fetched[i].err = &SpaceError{SpaceID: name, Err: err}
				return
			}
			if sp == nil {
				sp = &chatapi.Space{Name: name}
			} else if sp.Name == "" {
				sp.Name = name
			}

			pins, err := e.api.ListMessagePins(ctx, name)
			if err != nil {
				fetched[i].err = &SpaceError{SpaceID: name, SpaceName: sp.DisplayName, Err: err}
				return
			}
			fetched[i].space = sp
			fetched[i].pins = pins
		}(i, name)
	}
	wg.Wait()
	return fetched
}

func (e *Engine) hydratePinnedMessages(ctx context.Context, refs []pinMsgRef) ([]*chatapi.Message, int) {
	out := make([]*chatapi.Message, len(refs))
	failed := make([]bool, len(refs))

	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrentSpaces)

launch:
	for i, ref := range refs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break launch
		}
		wg.Add(1)
		go func(i int, msgName string) {
			defer wg.Done()
			defer func() { <-sem }()

			m, err := e.api.GetMessage(ctx, msgName)
			if err != nil {
				failed[i] = true
				return
			}
			out[i] = m
		}(i, ref.msgName)
	}
	wg.Wait()

	n := 0
	for _, f := range failed {
		if f {
			n++
		}
	}
	return out, n
}
