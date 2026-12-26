package chat

import (
	"context"
	"errors"
	"sync"
	"time"

	chatapi "google.golang.org/api/chat/v1"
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

	fetched, globalErr := e.fetchSpacesAndPins(ctx, spaceNames)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if globalErr != nil {
		return Result{}, globalErr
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
		return Result{}, formatAllSpacesFailedError(spaceErrs)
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
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
	}

	scans := make([]spaceScan, len(healthy))
	for i, h := range healthy {
		scans[i] = spaceScan{space: h.space}
	}

	if len(refs) > 0 {
		rawMsgs, failures, globalErr := e.hydratePinnedMessages(ctx, refs)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if globalErr != nil {
			return Result{}, globalErr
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
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	groups := group(scans, Query{AccountIndex: q.AccountIndex}, time.Time{}, e.dir)
	if !q.skipThreadTitles {
		e.resolveThreadTitles(ctx, groups)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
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

func (e *Engine) fetchSpacesAndPins(ctx context.Context, spaceNames []string) ([]pinSpaceFetch, error) {
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()

	fetched := make([]pinSpaceFetch, len(spaceNames))
	var wg sync.WaitGroup
	var globalMu sync.Mutex
	var globalErr error
	sem := make(chan struct{}, maxConcurrentSpaces)

	recordGlobal := func(err error) bool {
		if isGlobalAPIError(err) && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			globalMu.Lock()
			if globalErr == nil {
				globalErr = err
			}
			globalMu.Unlock()
			cancel()
			return true
		}
		return false
	}

launch:
	for i, name := range spaceNames {
		select {
		case sem <- struct{}{}:
		case <-fctx.Done():
			break launch
		}
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			defer func() { <-sem }()
			if fctx.Err() != nil {
				return
			}

			sp, err := e.api.GetSpace(fctx, name)
			if err != nil {
				if recordGlobal(err) || (fctx.Err() != nil && isContextErr(err)) {
					return
				}
				fetched[i].err = &SpaceError{SpaceID: name, Err: err}
				return
			}
			if sp == nil {
				sp = &chatapi.Space{Name: name}
			} else if sp.Name == "" {
				sp.Name = name
			}

			pins, err := e.api.ListMessagePins(fctx, name)
			if err != nil {
				if recordGlobal(err) || (fctx.Err() != nil && isContextErr(err)) {
					return
				}
				fetched[i].err = &SpaceError{SpaceID: name, SpaceName: sp.DisplayName, Err: err}
				return
			}
			fetched[i].space = sp
			fetched[i].pins = pins
		}(i, name)
	}
	wg.Wait()
	if globalErr != nil {
		return nil, globalErr
	}
	return fetched, nil
}

func (e *Engine) hydratePinnedMessages(ctx context.Context, refs []pinMsgRef) ([]*chatapi.Message, int, error) {
	hctx, cancel := context.WithCancel(ctx)
	defer cancel()

	out := make([]*chatapi.Message, len(refs))
	failed := make([]bool, len(refs))

	var wg sync.WaitGroup
	var globalMu sync.Mutex
	var globalErr error
	sem := make(chan struct{}, maxConcurrentSpaces)

launch:
	for i, ref := range refs {
		select {
		case sem <- struct{}{}:
		case <-hctx.Done():
			break launch
		}
		wg.Add(1)
		go func(i int, msgName string) {
			defer wg.Done()
			defer func() { <-sem }()
			if hctx.Err() != nil {
				return
			}

			m, err := e.api.GetMessage(hctx, msgName)
			if err != nil {
				if isGlobalAPIError(err) && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
					globalMu.Lock()
					if globalErr == nil {
						globalErr = err
					}
					globalMu.Unlock()
					cancel()
					return
				}
				failed[i] = true
				return
			}
			out[i] = m
		}(i, ref.msgName)
	}
	wg.Wait()
	if globalErr != nil {
		return nil, 0, globalErr
	}

	n := 0
	for _, f := range failed {
		if f {
			n++
		}
	}
	return out, n, nil
}
