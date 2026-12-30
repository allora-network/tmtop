package types

import (
	"fmt"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	ctypes "github.com/cometbft/cometbft/types"
)

const eventDedupHeightWindow = int64(32)

// EventDeduper suppresses duplicate CometBFT websocket events produced when
// fanning in from multiple RPC endpoints simultaneously.
//
// Design invariants:
//   - EventDataVote keys include BlockID.Hash so conflicting equivocating votes
//     for the same (height, round, voteType, validator) are NOT suppressed and
//     still reach equivocation detection.
//   - EventDataRoundState (NewRoundStep) enforces a monotonic leading edge on
//     (height, round, step) so step-timing metrics track the fastest RPC and
//     never regress when a lagging RPC delivers an earlier step.
//   - Memory is bounded to a sliding window of eventDedupHeightWindow heights
//     below maxHeight.
//
// Not concurrency-safe; intended for the single SubscribeCometBFT consumer loop.
type EventDeduper struct {
	maxHeight int64

	// Leading edge for EventDataRoundState (NewRoundStep).
	lastStepHeight int64
	lastStepRound  int32
	lastStep       int64

	// Per-height seen sets for votes and new-round events.
	seenVotes     map[int64]map[voteKey]struct{}
	seenNewRounds map[int64]map[newRoundKey]struct{}
}

type voteKey struct {
	round     int32
	voteType  cmtproto.SignedMsgType
	validator string
	blockHash string
}

type newRoundKey struct {
	round    int32
	step     string
	proposer string
}

func NewEventDeduper() *EventDeduper {
	return &EventDeduper{
		seenVotes:     make(map[int64]map[voteKey]struct{}),
		seenNewRounds: make(map[int64]map[newRoundKey]struct{}),
	}
}

// Filter returns a new slice containing only the non-duplicate events from in.
func (d *EventDeduper) Filter(in []ctypes.TMEventData) []ctypes.TMEventData {
	if len(in) == 0 {
		return nil
	}
	out := make([]ctypes.TMEventData, 0, len(in))
	for _, ev := range in {
		if d.allow(ev) {
			out = append(out, ev)
		}
	}
	return out
}

func (d *EventDeduper) allow(ev ctypes.TMEventData) bool {
	switch x := ev.(type) {
	case ctypes.EventDataVote:
		if x.Vote == nil {
			return false
		}
		h := x.Vote.Height
		if d.maxHeight > 0 && h < d.maxHeight-eventDedupHeightWindow {
			return false
		}
		d.advanceMaxHeight(h)

		bucket := d.seenVotes[h]
		if bucket == nil {
			bucket = make(map[voteKey]struct{})
			d.seenVotes[h] = bucket
		}
		k := voteKey{
			round:     x.Vote.Round,
			voteType:  x.Vote.Type,
			validator: x.Vote.ValidatorAddress.String(),
			blockHash: fmt.Sprintf("%X", x.Vote.BlockID.Hash),
		}
		if _, dup := bucket[k]; dup {
			return false
		}
		bucket[k] = struct{}{}
		return true

	case ctypes.EventDataNewRound:
		h := x.Height
		if d.maxHeight > 0 && h < d.maxHeight-eventDedupHeightWindow {
			return false
		}
		d.advanceMaxHeight(h)

		bucket := d.seenNewRounds[h]
		if bucket == nil {
			bucket = make(map[newRoundKey]struct{})
			d.seenNewRounds[h] = bucket
		}
		k := newRoundKey{
			round:    x.Round,
			step:     x.Step,
			proposer: x.Proposer.Address.String(),
		}
		if _, dup := bucket[k]; dup {
			return false
		}
		bucket[k] = struct{}{}
		return true

	case ctypes.EventDataRoundState:
		step, ok := ParseRoundStep(x.Step)
		if !ok {
			return true
		}
		stepInt := int64(step)
		if x.Height < d.lastStepHeight {
			return false
		}
		if x.Height == d.lastStepHeight && x.Round < d.lastStepRound {
			return false
		}
		if x.Height == d.lastStepHeight && x.Round == d.lastStepRound && stepInt <= d.lastStep {
			return false
		}
		d.lastStepHeight = x.Height
		d.lastStepRound = x.Round
		d.lastStep = stepInt
		d.advanceMaxHeight(x.Height)
		return true

	default:
		return true
	}
}

func (d *EventDeduper) advanceMaxHeight(h int64) {
	if h <= d.maxHeight {
		return
	}
	d.maxHeight = h
	cutoff := h - eventDedupHeightWindow
	for k := range d.seenVotes {
		if k < cutoff {
			delete(d.seenVotes, k)
		}
	}
	for k := range d.seenNewRounds {
		if k < cutoff {
			delete(d.seenNewRounds, k)
		}
	}
}
