package types

import (
	"testing"

	cnstypes "github.com/cometbft/cometbft/consensus/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	ctypes "github.com/cometbft/cometbft/types"
	"github.com/stretchr/testify/require"
)

func TestEventDeduperSuppressesDuplicatesAndPreservesEquivocation(t *testing.T) {
	d := NewEventDeduper()
	valAddr := ed25519.GenPrivKey().PubKey().Address()

	voteA := ctypes.EventDataVote{
		Vote: &ctypes.Vote{
			Type:             cmtproto.PrevoteType,
			Height:           100,
			Round:            0,
			ValidatorAddress: valAddr,
			BlockID:          ctypes.BlockID{Hash: []byte{0xAA, 0xBB}},
		},
	}
	voteADup := ctypes.EventDataVote{
		Vote: &ctypes.Vote{
			Type:             cmtproto.PrevoteType,
			Height:           100,
			Round:            0,
			ValidatorAddress: valAddr,
			BlockID:          ctypes.BlockID{Hash: []byte{0xAA, 0xBB}},
		},
	}
	// Equivocating vote: same (height, round, type, validator), different BlockID.Hash!
	voteEquiv := ctypes.EventDataVote{
		Vote: &ctypes.Vote{
			Type:             cmtproto.PrevoteType,
			Height:           100,
			Round:            0,
			ValidatorAddress: valAddr,
			BlockID:          ctypes.BlockID{Hash: []byte{0xCC, 0xDD}},
		},
	}

	got := d.Filter([]ctypes.TMEventData{voteA, voteADup, voteEquiv, voteEquiv})
	require.Len(t, got, 2, "identical votes deduplicated, conflicting block hash preserved")
	require.Equal(t, []byte{0xAA, 0xBB}, got[0].(ctypes.EventDataVote).Vote.BlockID.Hash.Bytes())
	require.Equal(t, []byte{0xCC, 0xDD}, got[1].(ctypes.EventDataVote).Vote.BlockID.Hash.Bytes())
}

func TestEventDeduperRoundStateLeadingEdgeMonotonic(t *testing.T) {
	d := NewEventDeduper()

	in := []ctypes.TMEventData{
		ctypes.EventDataRoundState{Height: 50, Round: 0, Step: cnstypes.RoundStepPropose.String()},
		ctypes.EventDataRoundState{Height: 50, Round: 0, Step: cnstypes.RoundStepPrevote.String()},
		// Lagging RPC replays Propose and Prevote for height 50 -> dropped
		ctypes.EventDataRoundState{Height: 50, Round: 0, Step: cnstypes.RoundStepPropose.String()},
		ctypes.EventDataRoundState{Height: 50, Round: 0, Step: cnstypes.RoundStepPrevote.String()},
		// Even older height 49 -> dropped
		ctypes.EventDataRoundState{Height: 49, Round: 1, Step: cnstypes.RoundStepCommit.String()},
		// Forward step -> allowed
		ctypes.EventDataRoundState{Height: 50, Round: 0, Step: cnstypes.RoundStepPrecommit.String()},
		// Next height -> allowed
		ctypes.EventDataRoundState{Height: 51, Round: 0, Step: cnstypes.RoundStepNewHeight.String()},
	}

	got := d.Filter(in)
	require.Len(t, got, 4)
	require.Equal(t, cnstypes.RoundStepPropose.String(), got[0].(ctypes.EventDataRoundState).Step)
	require.Equal(t, cnstypes.RoundStepPrevote.String(), got[1].(ctypes.EventDataRoundState).Step)
	require.Equal(t, cnstypes.RoundStepPrecommit.String(), got[2].(ctypes.EventDataRoundState).Step)
	require.Equal(t, int64(51), got[3].(ctypes.EventDataRoundState).Height)
}

func TestEventDeduperNewRoundAndWindowEviction(t *testing.T) {
	d := NewEventDeduper()
	propAddr := ed25519.GenPrivKey().PubKey().Address()

	nr1 := ctypes.EventDataNewRound{
		Height:   10,
		Round:    0,
		Step:     cnstypes.RoundStepNewRound.String(),
		Proposer: ctypes.ValidatorInfo{Address: propAddr},
	}
	require.Len(t, d.Filter([]ctypes.TMEventData{nr1, nr1}), 1)

	// Advance far beyond the height window so height 10 is evicted and dropped.
	nrFar := ctypes.EventDataNewRound{
		Height:   10 + eventDedupHeightWindow + 5,
		Round:    0,
		Step:     cnstypes.RoundStepNewRound.String(),
		Proposer: ctypes.ValidatorInfo{Address: propAddr},
	}
	require.Len(t, d.Filter([]ctypes.TMEventData{nrFar}), 1)
	require.Empty(t, d.Filter([]ctypes.TMEventData{nr1}), "stale events outside window are dropped")
	_, stillStored := d.seenNewRounds[10]
	require.False(t, stillStored, "old height buckets must be evicted")
}
