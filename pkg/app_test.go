package pkg

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	configPkg "main/pkg/config"
	"main/pkg/db"
	dbmocks "main/pkg/db/mocks"
	displaymocks "main/pkg/display/mocks"
	fetchermocks "main/pkg/fetcher/mocks"
	"main/pkg/types"

	butils "github.com/brynbellomy/go-utils"
	cnstypes "github.com/cometbft/cometbft/consensus/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	ctypes "github.com/cometbft/cometbft/types"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func makeTestValidator(t *testing.T, power int64) types.TMValidator {
	t.Helper()
	pk := ed25519.GenPrivKey().PubKey()
	return types.TMValidator{
		CometValidator: &ctypes.Validator{
			Address:     pk.Address(),
			PubKey:      pk,
			VotingPower: power,
		},
	}
}

func newTestApp(t *testing.T, cfg *configPkg.Config) (*App, *fetchermocks.MockFetcher, *displaymocks.MockDisplay, *dbmocks.MockConsensusStorer) {
	t.Helper()
	f := fetchermocks.NewMockFetcher(t)
	d := displaymocks.NewMockDisplay(t)
	store := dbmocks.NewMockConsensusStorer(t)
	logger := zerolog.Nop()
	state := types.NewState(cfg.RPCHost, logger)

	app := &App{
		Logger:              logger,
		Config:              cfg,
		DisplayWrapper:      d,
		State:               state,
		ConsensusStore:      store,
		DataFetcher:         f,
		validatorsRefreshCh: make(chan struct{}, 1),
		chStop:              make(chan struct{}),
		wgDone:              &sync.WaitGroup{},
	}
	return app, f, d, store
}

func TestRefreshConsensusDoesNotFetchValidators(t *testing.T) {
	cfg := &configPkg.Config{
		RPCHost:               "http://rpc-a:26657",
		RefreshRate:           300 * time.Millisecond,
		ValidatorsRefreshRate: time.Minute,
		NetInfoRefreshRate:    10 * time.Second,
	}
	app, f, d, store := newTestApp(t, cfg)

	val := makeTestValidator(t, 100)
	cachedVals := types.TMValidators{val}
	app.State.SetTMValidators(cachedVals)
	app.State.VotesByRound.AddProposer(42, 0, val.GetDisplayAddress())

	proposerAddr := val.CometValidator.Address
	f.EXPECT().GetConsensusState().Return(&cnstypes.RoundState{
		Height:    42,
		Round:     0,
		Step:      cnstypes.RoundStepPropose,
		StartTime: time.Unix(1700000000, 0),
		Validators: &ctypes.ValidatorSet{
			Proposer: &ctypes.Validator{Address: proposerAddr},
		},
	}, nil).Once()

	// Note: GetValidators is intentionally NOT expected here.
	store.EXPECT().StoreValidators(mock.Anything, int64(42), cachedVals).Return(nil).Once()
	store.EXPECT().StoreRoundData(mock.Anything, int64(42), int32(0), mock.Anything, cachedVals).Return(nil).Once()
	d.EXPECT().SetState(app.State).Return().Once()

	app.RefreshConsensus()

	h, r, s, _ := app.State.GetConsensusHeight()
	require.Equal(t, int64(42), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(cnstypes.RoundStepPropose), s)
}

func TestRefreshConsensusTriggersValidatorsRefreshWhenEmpty(t *testing.T) {
	cfg := &configPkg.Config{
		RPCHost:               "http://rpc-a:26657",
		RefreshRate:           300 * time.Millisecond,
		ValidatorsRefreshRate: time.Minute,
	}
	app, f, d, _ := newTestApp(t, cfg)
	app.ConsensusStore = db.NopConsensusStore{}

	f.EXPECT().GetConsensusState().Return(&cnstypes.RoundState{
		Height: 10,
		Round:  0,
		Step:   cnstypes.RoundStepNewRound,
	}, nil).Once()
	d.EXPECT().SetState(app.State).Return().Once()

	app.RefreshConsensus()

	select {
	case <-app.validatorsRefreshCh:
	default:
		t.Fatal("expected RefreshConsensus to trigger a validator refresh when cached validators are empty")
	}
}

func TestValidatorsRefresherTriggersOnStartupEmptyAndRPCSwitch(t *testing.T) {
	cfg := &configPkg.Config{
		RPCHost:               "http://rpc-a:26657",
		RefreshRate:           300 * time.Millisecond,
		ValidatorsRefreshRate: time.Hour, // disable periodic ticks during test
	}
	app, f, d, _ := newTestApp(t, cfg)
	app.ConsensusStore = db.NopConsensusStore{}
	d.EXPECT().SetState(app.State).Return().Maybe()

	val1 := makeTestValidator(t, 100)
	val2 := makeTestValidator(t, 200)

	var calls atomic.Int32
	callDone := make(chan int32, 10)

	f.EXPECT().GetValidators().RunAndReturn(func() ([]types.TMValidator, error) {
		n := calls.Add(1)
		defer func() { callDone <- n }()
		switch n {
		case 1:
			// Simulate transient startup failure.
			return nil, errors.New("temporary 502")
		case 2:
			return []types.TMValidator{val1}, nil
		default:
			return []types.TMValidator{val2}, nil
		}
	})

	app.spawn(app.runValidatorsRefresher)
	defer func() {
		close(app.chStop)
		app.wgDone.Wait()
	}()

	// 1. Startup fetch happens immediately and fails.
	require.Equal(t, int32(1), <-callDone)
	require.Empty(t, app.State.GetTMValidators())
	require.Error(t, app.State.GetValidatorsError())

	// 2. Trigger while empty immediately retries and populates validators.
	app.TriggerValidatorsRefresh()
	require.Equal(t, int32(2), <-callDone)
	require.Eventually(t, func() bool {
		return len(app.State.GetTMValidators()) == 1 && app.State.GetValidatorsError() == nil
	}, time.Second, 5*time.Millisecond)

	// Triggering while validators are already populated must NOT cause a redundant fetch.
	app.TriggerValidatorsRefresh()
	select {
	case n := <-callDone:
		t.Fatalf("unexpected validator refresh #%d when validators were already populated", n)
	case <-time.After(40 * time.Millisecond):
	}

	// 3. Switching RPC URL triggers an immediate validator refresh even when populated.
	app.State.SetCurrentRPCURL("http://rpc-b:26657")
	require.Equal(t, int32(3), <-callDone)
	require.Eventually(t, func() bool {
		vals := app.State.GetTMValidators()
		return len(vals) == 1 && vals[0].CometValidator.VotingPower == 200
	}, time.Second, 5*time.Millisecond)
}

func TestRefreshValidatorsStoresValidatorsWhenHeightKnown(t *testing.T) {
	cfg := &configPkg.Config{
		RPCHost:               "http://rpc-a:26657",
		ValidatorsRefreshRate: time.Minute,
	}
	app, f, d, store := newTestApp(t, cfg)
	app.State.SetConsensusHeight(77, 0, int64(cnstypes.RoundStepPropose), time.Now())

	val := makeTestValidator(t, 50)
	f.EXPECT().GetValidators().Return([]types.TMValidator{val}, nil).Once()
	store.EXPECT().StoreValidators(mock.Anything, int64(77), types.TMValidators{val}).Return(nil).Once()
	d.EXPECT().SetState(app.State).Return().Once()

	app.RefreshValidators()
	require.Len(t, app.State.GetTMValidators(), 1)
	require.NoError(t, app.State.GetValidatorsError())
}

func TestRefreshConsensusDoesNotRegressBehindWebSocketEvents(t *testing.T) {
	cfg := &configPkg.Config{
		RPCHost:               "http://rpc-a:26657",
		RefreshRate:           300 * time.Millisecond,
		ValidatorsRefreshRate: time.Minute,
	}
	app, f, d, store := newTestApp(t, cfg)

	val := makeTestValidator(t, 100)
	app.State.SetTMValidators(types.TMValidators{val})

	// WebSocket stream advances state to height 500, round 0, Prevote.
	app.State.AddCometBFTEvents([]ctypes.TMEventData{
		ctypes.EventDataRoundState{
			Height: 500,
			Round:  0,
			Step:   cnstypes.RoundStepPrevote.String(),
		},
	})

	// Subsequent HTTP /consensus_state hits a stale cache at height 499.
	f.EXPECT().GetConsensusState().Return(&cnstypes.RoundState{
		Height:    499,
		Round:     0,
		Step:      cnstypes.RoundStepCommit,
		StartTime: time.Unix(1700000000, 0),
	}, nil).Once()
	// StoreValidators should NOT be called for stale height 499 < 500.
	_ = store
	d.EXPECT().SetState(app.State).Return().Once()

	app.RefreshConsensus()

	h, r, step, _ := app.State.GetConsensusHeight()
	require.Equal(t, int64(500), h)
	require.Equal(t, int64(0), r)
	require.Equal(t, int64(cnstypes.RoundStepPrevote), step)
}

func TestSubscribeCometBFTDeduplicatesFannedInEvents(t *testing.T) {
	cfg := &configPkg.Config{
		RPCHost: "http://rpc-a:26657",
		RPCHosts: []string{
			"http://rpc-a:26657",
			"http://rpc-b:26657",
		},
	}
	app, f, d, store := newTestApp(t, cfg)

	capturedMBCh := make(chan *butils.Mailbox[ctypes.TMEventData], 1)
	f.EXPECT().Subscribe(mock.Anything, []string{"Vote"}).Once()
	f.EXPECT().Subscribe(mock.Anything, []string{"NewRound"}).Once()
	f.EXPECT().Subscribe(mock.Anything, []string{"NewRoundStep"}).Run(func(mb *butils.Mailbox[ctypes.TMEventData], _ ...string) {
		capturedMBCh <- mb
	}).Once()

	var storedCount atomic.Int32
	store.EXPECT().StoreCometBFTEvents(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, events []ctypes.TMEventData, _ types.TMValidators) error {
			storedCount.Add(int32(len(events)))
			return nil
		},
	).Maybe()
	d.EXPECT().SetState(app.State).Return().Maybe()

	app.spawn(app.SubscribeCometBFT)
	defer func() {
		close(app.chStop)
		app.wgDone.Wait()
	}()

	var capturedMB *butils.Mailbox[ctypes.TMEventData]
	select {
	case capturedMB = <-capturedMBCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Subscribe call")
	}

	valAddr := ed25519.GenPrivKey().PubKey().Address()
	vote := ctypes.EventDataVote{
		Vote: &ctypes.Vote{
			Type:             cmtproto.PrevoteType,
			Height:           700,
			Round:            0,
			ValidatorAddress: valAddr,
			BlockID:          ctypes.BlockID{Hash: []byte{0x01, 0x02}},
		},
	}
	step := ctypes.EventDataRoundState{
		Height: 700,
		Round:  0,
		Step:   cnstypes.RoundStepPrevote.String(),
	}

	// Simulate two RPCs delivering the exact same vote + step events.
	capturedMB.Deliver(step)
	capturedMB.Deliver(vote)
	capturedMB.Deliver(step)
	capturedMB.Deliver(vote)

	require.Eventually(t, func() bool {
		h, _, s, _ := app.State.GetConsensusHeight()
		return h == 700 && s == int64(cnstypes.RoundStepPrevote)
	}, time.Second, 5*time.Millisecond)

	// Allow any duplicate batch to drain; StoreCometBFTEvents must only see the 2 unique events.
	time.Sleep(30 * time.Millisecond)
	require.Equal(t, int32(2), storedCount.Load())
}
