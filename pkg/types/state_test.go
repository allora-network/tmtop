package types

import (
	"errors"
	"sync"
	"testing"
	"time"

	cnstypes "github.com/cometbft/cometbft/consensus/types"
	ctypes "github.com/cometbft/cometbft/types"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

// TestStateConcurrentAccess hits every setter and getter from many
// goroutines at once. With race detector enabled this is the
// regression test for the data races that motivated Phase 3.2.
func TestStateConcurrentAccess(t *testing.T) {
	s := NewState("http://localhost:26657", zerolog.Nop())

	const goroutines = 10
	const iterations = 200

	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				// writers
				s.SetConsensusHeight(int64(j), int64(j%5), int64(j%3), time.Now())
				s.SetBlockTime(time.Duration(j) * time.Millisecond)
				s.SetUpgrade(&Upgrade{Name: "test", Height: int64(j)})
				s.SetConsensusStateError(errors.New("test"))
				s.SetTMValidators(TMValidators{})

				// readers
				_, _, _, _ = s.GetConsensusHeight()
				_ = s.GetBlockTime()
				_ = s.GetUpgrade()
				_ = s.GetConsensusStateError()
				_ = s.GetTMValidators()
			}
		}(i)
	}

	wg.Wait()
}

// TestStateRoundDataMapConcurrentAccess exercises the sub-map's own
// internal mutex via State's interface. AddCometBFTEvents goes
// straight through to RoundDataMap so we can test it without setting
// up CometBFT events directly.
func TestStateRoundDataMapConcurrentAccess(t *testing.T) {
	s := NewState("http://localhost:26657", zerolog.Nop())

	const goroutines = 8
	const iterations = 100

	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				s.VotesByRound.AddProposer(int64(j), int32(id), "validator-x")

				// Read back, no assertions — just race detector.
				_ = s.VotesByRound.GetProposers(int64(j), int32(id))
			}
		}(i)
	}

	wg.Wait()
}

// TestRPCManagementCurrentURL covers the RPC setter/getter pair —
// the simplest end-to-end shape used by every refresh goroutine.
func TestRPCManagementCurrentURL(t *testing.T) {
	const seedURL = "http://seed:26657"
	s := NewState(seedURL, zerolog.Nop())

	rpc := s.CurrentRPC()
	require.Equal(t, seedURL, rpc.URL, "seed URL should be reachable as the current RPC even before AddKnownRPC")

	s.AddKnownRPC(RPC{URL: "http://other:26657", Moniker: "other"})
	s.SetCurrentRPCURL("http://other:26657")

	got := s.CurrentRPC()
	require.Equal(t, "http://other:26657", got.URL)
	require.Equal(t, "other", got.Moniker, "switching current RPC to a known URL should resolve its full record")
}

func TestSetConsensusHeightMonotonic(t *testing.T) {
	s := NewState("http://rpc-a:26657", zerolog.Nop())

	t1 := time.Unix(1700000001, 0)
	t2 := time.Unix(1700000002, 0)
	t3 := time.Unix(1700000003, 0)

	// Initial advance.
	s.SetConsensusHeight(100, 1, int64(cnstypes.RoundStepPropose), t1)
	h, r, step, st := s.GetConsensusHeight()
	require.Equal(t, int64(100), h)
	require.Equal(t, int64(1), r)
	require.Equal(t, int64(cnstypes.RoundStepPropose), step)
	require.Equal(t, t1, st)

	// Regressive height is ignored.
	s.SetConsensusHeight(99, 5, int64(cnstypes.RoundStepCommit), t2)
	h, r, step, st = s.GetConsensusHeight()
	require.Equal(t, int64(100), h)
	require.Equal(t, int64(1), r)
	require.Equal(t, int64(cnstypes.RoundStepPropose), step)
	require.Equal(t, t1, st)

	// Same height, regressive round is ignored.
	s.SetConsensusHeight(100, 0, int64(cnstypes.RoundStepCommit), t2)
	h, r, step, st = s.GetConsensusHeight()
	require.Equal(t, int64(100), h)
	require.Equal(t, int64(1), r)
	require.Equal(t, int64(cnstypes.RoundStepPropose), step)
	require.Equal(t, t1, st)

	// Same height and round, regressive step is ignored.
	s.SetConsensusHeight(100, 1, int64(cnstypes.RoundStepNewRound), t2)
	h, r, step, st = s.GetConsensusHeight()
	require.Equal(t, int64(100), h)
	require.Equal(t, int64(1), r)
	require.Equal(t, int64(cnstypes.RoundStepPropose), step)
	require.Equal(t, t1, st)

	// Equal tuple refines StartTime when non-zero.
	s.SetConsensusHeight(100, 1, int64(cnstypes.RoundStepPropose), t2)
	_, _, _, st = s.GetConsensusHeight()
	require.Equal(t, t2, st)

	// Advancing step within the same (height, round) with zero StartTime preserves StartTime.
	s.SetConsensusHeight(100, 1, int64(cnstypes.RoundStepPrevote), time.Time{})
	h, r, step, st = s.GetConsensusHeight()
	require.Equal(t, int64(100), h)
	require.Equal(t, int64(1), r)
	require.Equal(t, int64(cnstypes.RoundStepPrevote), step)
	require.Equal(t, t2, st)

	// Advancing round resets step cleanly.
	s.SetConsensusHeight(100, 2, int64(cnstypes.RoundStepNewRound), t3)
	h, r, step, st = s.GetConsensusHeight()
	require.Equal(t, int64(100), h)
	require.Equal(t, int64(2), r)
	require.Equal(t, int64(cnstypes.RoundStepNewRound), step)
	require.Equal(t, t3, st)

	// Advancing height resets round/step cleanly.
	s.SetConsensusHeight(101, 0, int64(cnstypes.RoundStepNewHeight), time.Time{})
	h, r, step, st = s.GetConsensusHeight()
	require.Equal(t, int64(101), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(cnstypes.RoundStepNewHeight), step)
	require.True(t, st.After(t3), "new height with zero StartTime should refresh StartTime")
}

func TestConsensusHeightResetAndRPCSwitch(t *testing.T) {
	s := NewState("http://rpc-a:26657", zerolog.Nop())

	s.SetConsensusHeight(500, 2, int64(cnstypes.RoundStepPrecommit), time.Now())

	// Setting the same RPC URL must NOT reset consensus height.
	s.SetCurrentRPCURL("http://rpc-a:26657")
	h, r, step, _ := s.GetConsensusHeight()
	require.Equal(t, int64(500), h)
	require.Equal(t, int64(2), r)
	require.Equal(t, int64(cnstypes.RoundStepPrecommit), step)

	// Switching to a different RPC resets consensus height so a lower chain height is accepted.
	s.SetCurrentRPCURL("http://rpc-b:26657")
	h, r, step, _ = s.GetConsensusHeight()
	require.Equal(t, int64(0), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(0), step)

	s.SetConsensusHeight(12, 0, int64(cnstypes.RoundStepPropose), time.Now())
	h, _, _, _ = s.GetConsensusHeight()
	require.Equal(t, int64(12), h)

	// Explicit ResetConsensusHeight works the same way.
	s.ResetConsensusHeight()
	s.SetConsensusHeight(5, 0, int64(cnstypes.RoundStepNewHeight), time.Now())
	h, _, _, _ = s.GetConsensusHeight()
	require.Equal(t, int64(5), h)
}

func TestParseRoundStep(t *testing.T) {
	allSteps := []cnstypes.RoundStepType{
		cnstypes.RoundStepNewHeight,
		cnstypes.RoundStepNewRound,
		cnstypes.RoundStepPropose,
		cnstypes.RoundStepPrevote,
		cnstypes.RoundStepPrevoteWait,
		cnstypes.RoundStepPrecommit,
		cnstypes.RoundStepPrecommitWait,
		cnstypes.RoundStepCommit,
	}
	for _, want := range allSteps {
		got, ok := ParseRoundStep(want.String())
		require.True(t, ok, "expected step %q to parse", want.String())
		require.Equal(t, want, got)
	}

	_, ok := ParseRoundStep("RoundStepUnknown")
	require.False(t, ok)
	_, ok = ParseRoundStep("")
	require.False(t, ok)
}

func TestAddCometBFTEventsAdvancesMonotonically(t *testing.T) {
	s := NewState("http://rpc-a:26657", zerolog.Nop())

	proposerAddr := ctypes.Address("01234567890123456789")

	// WS NewRound advances height/round/step and records proposer.
	s.AddCometBFTEvents([]ctypes.TMEventData{
		ctypes.EventDataNewRound{
			Height: 200,
			Round:  0,
			Step:   cnstypes.RoundStepNewRound.String(),
			Proposer: ctypes.ValidatorInfo{
				Address: proposerAddr,
				Index:   0,
			},
		},
	})
	h, r, step, _ := s.GetConsensusHeight()
	require.Equal(t, int64(200), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(cnstypes.RoundStepNewRound), step)
	require.Contains(t, s.VotesByRound.GetProposers(200, 0), proposerAddr.String())

	// WS NewRoundStep (EventDataRoundState) advances through Propose -> Prevote -> Precommit.
	s.AddCometBFTEvents([]ctypes.TMEventData{
		ctypes.EventDataRoundState{Height: 200, Round: 0, Step: cnstypes.RoundStepPropose.String()},
		ctypes.EventDataRoundState{Height: 200, Round: 0, Step: cnstypes.RoundStepPrevote.String()},
		ctypes.EventDataRoundState{Height: 200, Round: 0, Step: cnstypes.RoundStepPrecommit.String()},
	})
	h, r, step, _ = s.GetConsensusHeight()
	require.Equal(t, int64(200), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(cnstypes.RoundStepPrecommit), step)

	// Stale HTTP poll behind WS is rejected.
	s.SetConsensusHeight(199, 0, int64(cnstypes.RoundStepCommit), time.Unix(1700000000, 0))
	s.SetConsensusHeight(200, 0, int64(cnstypes.RoundStepPropose), time.Unix(1700000001, 0))
	h, r, step, _ = s.GetConsensusHeight()
	require.Equal(t, int64(200), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(cnstypes.RoundStepPrecommit), step)

	// Unknown step string is ignored without corrupting state.
	s.AddCometBFTEvents([]ctypes.TMEventData{
		ctypes.EventDataRoundState{Height: 201, Round: 0, Step: "BogusStep"},
	})
	h, _, _, _ = s.GetConsensusHeight()
	require.Equal(t, int64(200), h)

	// NewRound with empty step defaults to RoundStepNewRound.
	s.AddCometBFTEvents([]ctypes.TMEventData{
		ctypes.EventDataNewRound{Height: 201, Round: 0, Step: ""},
	})
	h, r, step, _ = s.GetConsensusHeight()
	require.Equal(t, int64(201), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(cnstypes.RoundStepNewRound), step)

	// Nil vote inside EventDataVote does not panic.
	s.AddCometBFTEvents([]ctypes.TMEventData{
		ctypes.EventDataVote{Vote: nil},
	})
}
