package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap/zapcore"

	"github.com/cadence-workflow/shard-manager/common"
	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/log/testlogger"
	"github.com/cadence-workflow/shard-manager/common/metrics"
	"github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/cache"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/config"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/namespaces/manager"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

func TestHeartbeat(t *testing.T) {
	ctx := context.Background()
	namespace := "test-namespace"
	rangeNamespace := "test-namespace-range"
	executorID := "test-executor"
	now := time.Now().UTC()

	// Test Case 1: First Heartbeat
	t.Run("FirstHeartbeat", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := newTestExecutorHandler(t, mockStore, mockTimeSource)

		req := &types.ExecutorHeartbeatRequest{
			Namespace:  namespace,
			ExecutorID: executorID,
			Status:     types.ExecutorStatusACTIVE,
			HostMetadata: &types.HostMetadata{
				HostName: "host-name",
			},
			Tags: map[string][]string{"zone": {"zone-1"}},
		}

		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{}, store.ErrExecutorNotFound)
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), namespace, executorID, store.HeartbeatState{
			LastHeartbeat: now,
			Status:        types.ExecutorStatusACTIVE,
			HostMetadata:  &types.HostMetadata{HostName: "host-name"},
			Tags:          map[string][]string{"zone": {"zone-1"}},
		})
		_, err := handler.Heartbeat(ctx, req)
		require.NoError(t, err)
	})

	// Test Case 2: Subsequent heartbeat records a new heartbeat
	t.Run("SubsequentHeartbeatRecords", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := newTestExecutorHandler(t, mockStore, mockTimeSource)

		reports := map[string]*types.ShardStatusReport{
			"shard-1": {Status: types.ShardStatusREADY, ShardLoad: 12.3},
		}
		req := &types.ExecutorHeartbeatRequest{
			Namespace:          namespace,
			ExecutorID:         executorID,
			Status:             types.ExecutorStatusACTIVE,
			ShardStatusReports: reports,
		}

		previousHeartbeat := store.HeartbeatState{
			LastHeartbeat: now,
			Status:        types.ExecutorStatusACTIVE,
		}

		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{
			Heartbeat: &previousHeartbeat,
		}, nil)
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), namespace, executorID, store.HeartbeatState{
			LastHeartbeat:  now,
			Status:         types.ExecutorStatusACTIVE,
			ReportedShards: reports,
		})

		_, err := handler.Heartbeat(ctx, req)
		require.NoError(t, err)
	})

	// Test Case 3: Status Change (with update)
	t.Run("StatusChange", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := newTestExecutorHandler(t, mockStore, mockTimeSource)

		req := &types.ExecutorHeartbeatRequest{
			Namespace:  namespace,
			ExecutorID: executorID,
			Status:     types.ExecutorStatusDRAINING, // Status changed
		}

		previousHeartbeat := store.HeartbeatState{
			LastHeartbeat: now,
			Status:        types.ExecutorStatusACTIVE,
		}

		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{
			Heartbeat: &previousHeartbeat,
		}, nil)
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), namespace, executorID, store.HeartbeatState{
			LastHeartbeat: now,
			Status:        types.ExecutorStatusDRAINING,
		})
		_, err := handler.Heartbeat(ctx, req)
		require.NoError(t, err)
	})

	t.Run("UnknownNamespace", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		// No expectations: an unknown namespace must not reach storage.
		mockStore := store.NewMockStore(ctrl)
		handler := newTestExecutorHandler(t, mockStore, clock.NewMockedTimeSource())

		_, err := handler.Heartbeat(ctx, &types.ExecutorHeartbeatRequest{
			Namespace:  "unknown",
			ExecutorID: executorID,
			Status:     types.ExecutorStatusACTIVE,
		})

		require.Equal(t, &types.NamespaceNotFoundError{Namespace: "unknown"}, err)
	})

	// Test Case 4: Storage Error
	t.Run("StorageError", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSource()
		handler := newTestExecutorHandler(t, mockStore, mockTimeSource)

		req := &types.ExecutorHeartbeatRequest{
			Namespace:  namespace,
			ExecutorID: executorID,
			Status:     types.ExecutorStatusACTIVE,
		}

		expectedErr := errors.New("storage is down")
		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{}, expectedErr)

		_, err := handler.Heartbeat(ctx, req)
		require.Error(t, err)
		require.Contains(t, err.Error(), expectedErr.Error())
	})

	t.Run("StatisticsErrorDoesNotFailHeartbeat", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		logger, logs := testlogger.NewObserved(t)
		handler := NewExecutorHandler(logger, newTestExecutorNamespaces(t, nil), mockStore, mockTimeSource, newTestShardDistributorConfig(config.LoadBalancingModeGREEDY), metrics.NoopClient)

		const assignmentModRevision = int64(42)
		reports := map[string]*types.ShardStatusReport{
			"shard-1": {ShardLoad: 12.3},
		}

		req := &types.ExecutorHeartbeatRequest{
			Namespace:          namespace,
			ExecutorID:         executorID,
			Status:             types.ExecutorStatusACTIVE,
			ShardStatusReports: reports,
		}
		assignedState := &store.AssignedState{
			AssignedShards: map[string]*types.ShardAssignment{
				"shard-1": {Status: types.AssignmentStatusREADY},
			},
			ModRevision: assignmentModRevision,
		}

		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{
			Assignment: assignedState,
		}, nil)
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), namespace, executorID, gomock.Any()).Return(nil)
		mockStore.EXPECT().RecordShardStatistics(gomock.Any(), namespace, executorID, assignmentModRevision, gomock.Any()).Return(assert.AnError)

		response, err := handler.Heartbeat(ctx, req)
		require.NoError(t, err)
		require.Equal(t, assignedState.AssignedShards, response.ShardAssignments)

		entries := logs.FilterMessage("failed to record shard statistics").All()
		require.Len(t, entries, 1)
		assert.Equal(t, zapcore.WarnLevel, entries[0].Level)
	})

	t.Run("RangeNamespaceWithoutCover", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockCache := cache.NewMockShardCache(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := NewExecutorHandler(testlogger.New(t), newTestExecutorNamespaces(t, mockCache), mockStore, mockTimeSource, newTestShardDistributorConfig(config.LoadBalancingModeGREEDY), metrics.NewMockClient(ctrl))

		req := &types.ExecutorHeartbeatRequest{
			Namespace:  rangeNamespace,
			ExecutorID: executorID,
			Status:     types.ExecutorStatusACTIVE,
		}
		mockStore.EXPECT().GetExecutorState(gomock.Any(), rangeNamespace, executorID).Return(store.ExecutorState{}, nil)
		// The heartbeat is recorded even without a cover, since the leader needs it to create one.
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), rangeNamespace, executorID, gomock.Any()).Return(nil)
		mockCache.EXPECT().RangeCover().Return(nil)

		_, err := handler.Heartbeat(ctx, req)
		require.ErrorAs(t, err, new(*types.InternalServiceError))
	})

	t.Run("RangeNamespaceSendsOwnedRanges", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockCache := cache.NewMockShardCache(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := NewExecutorHandler(testlogger.New(t), newTestExecutorNamespaces(t, mockCache), mockStore, mockTimeSource, newTestShardDistributorConfig(config.LoadBalancingModeGREEDY), metrics.NewMockClient(ctrl))

		split, top := []byte{0x80, 0, 0, 0, 0, 0, 0, 0}, []byte{0xc0, 0, 0, 0, 0, 0, 0, 0}
		low, err := types.NewRange(make([]byte, 8), split)
		require.NoError(t, err)
		mid, err := types.NewRange(split, top)
		require.NoError(t, err)
		high, err := types.NewFinalRange(top)
		require.NoError(t, err)
		cover, err := store.NewRangeCover([]*store.RangeAssignment{
			{ID: "range-1", Range: low, ExecutorID: executorID, Status: types.AssignmentStatusREADY},
			{ID: "range-2", Range: mid, ExecutorID: "other-executor", Status: types.AssignmentStatusREADY},
			{ID: "range-3", Range: high, ExecutorID: executorID, Status: types.AssignmentStatusREADY},
		})
		require.NoError(t, err)

		req := &types.ExecutorHeartbeatRequest{
			Namespace:          rangeNamespace,
			ExecutorID:         executorID,
			Status:             types.ExecutorStatusACTIVE,
			ShardStatusReports: map[string]*types.ShardStatusReport{"shard-1": {ShardLoad: 1}},
		}
		// A namespace switched from fixed can still have a stored assignment for the executor.
		// The strict mocks fail if that leftover assignment is used for statistics or metrics.
		mockStore.EXPECT().GetExecutorState(gomock.Any(), rangeNamespace, executorID).Return(store.ExecutorState{
			Assignment: &store.AssignedState{AssignedShards: makeReadyAssignedShards("shard-1"), LastUpdated: now},
		}, nil)
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), rangeNamespace, executorID, gomock.Any()).Return(nil)
		mockCache.EXPECT().RangeCover().Return(cover)

		response, err := handler.Heartbeat(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, &types.ExecutorHeartbeatResponse{
			RangeAssignments: []*types.RangeAssignment{
				{ID: "range-1", Range: low, ExecutorID: executorID, Status: types.AssignmentStatusREADY},
				{ID: "range-3", Range: high, ExecutorID: executorID, Status: types.AssignmentStatusREADY},
			},
			MigrationMode: types.MigrationModeONBOARDED,
		}, response)
	})

	t.Run("RangeNamespaceOwnsNoRanges", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockCache := cache.NewMockShardCache(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := NewExecutorHandler(testlogger.New(t), newTestExecutorNamespaces(t, mockCache), mockStore, mockTimeSource, newTestShardDistributorConfig(config.LoadBalancingModeGREEDY), metrics.NewMockClient(ctrl))

		whole, err := types.NewFinalRange(make([]byte, 8))
		require.NoError(t, err)
		cover, err := store.NewRangeCover([]*store.RangeAssignment{{ID: "range-1", Range: whole, ExecutorID: "other-executor", Status: types.AssignmentStatusREADY}})
		require.NoError(t, err)

		req := &types.ExecutorHeartbeatRequest{
			Namespace:  rangeNamespace,
			ExecutorID: executorID,
			Status:     types.ExecutorStatusACTIVE,
		}
		mockStore.EXPECT().GetExecutorState(gomock.Any(), rangeNamespace, executorID).Return(store.ExecutorState{}, nil)
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), rangeNamespace, executorID, gomock.Any()).Return(nil)
		mockCache.EXPECT().RangeCover().Return(cover)

		// An executor that lost its last range must get an empty answer, since an error makes it keep the range.
		response, err := handler.Heartbeat(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, &types.ExecutorHeartbeatResponse{RangeAssignments: []*types.RangeAssignment{}, MigrationMode: types.MigrationModeONBOARDED}, response)
	})

	// Test Case 9: Heartbeat with metadata validation failure - too many keys
	t.Run("MetadataValidationTooManyKeys", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := newTestExecutorHandler(t, mockStore, mockTimeSource)

		// Create metadata with more than max allowed keys
		metadata := make(map[string]string)
		for i := 0; i < _maxMetadataKeys+1; i++ {
			metadata[string(rune('a'+i))] = "value"
		}

		req := &types.ExecutorHeartbeatRequest{
			Namespace:  namespace,
			ExecutorID: executorID,
			Status:     types.ExecutorStatusACTIVE,
			Metadata:   metadata,
		}

		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{}, store.ErrExecutorNotFound)

		_, err := handler.Heartbeat(ctx, req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid metadata: metadata has 33 keys, which exceeds the maximum of 32")
	})

	t.Run("NormalizesHostName", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := newTestExecutorHandler(t, mockStore, mockTimeSource)

		req := &types.ExecutorHeartbeatRequest{
			Namespace:    namespace,
			ExecutorID:   executorID,
			Status:       types.ExecutorStatusACTIVE,
			HostMetadata: &types.HostMetadata{HostName: "host/name@zone"},
		}

		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{}, store.ErrExecutorNotFound)
		mockStore.EXPECT().RecordHeartbeat(gomock.Any(), namespace, executorID, store.HeartbeatState{
			LastHeartbeat: now,
			Status:        types.ExecutorStatusACTIVE,
			HostMetadata:  &types.HostMetadata{HostName: "host_name_zone"},
		})

		_, err := handler.Heartbeat(ctx, req)
		require.NoError(t, err)
	})

	t.Run("RejectsInvalidTags", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockStore := store.NewMockStore(ctrl)
		mockTimeSource := clock.NewMockedTimeSourceAt(now)
		handler := newTestExecutorHandler(t, mockStore, mockTimeSource)

		req := &types.ExecutorHeartbeatRequest{
			Namespace:  namespace,
			ExecutorID: executorID,
			Status:     types.ExecutorStatusACTIVE,
			Tags:       map[string][]string{"zone": {"zone/1"}},
		}

		mockStore.EXPECT().GetExecutorState(gomock.Any(), namespace, executorID).Return(store.ExecutorState{}, store.ErrExecutorNotFound)

		_, err := handler.Heartbeat(ctx, req)
		require.Equal(t, types.BadRequestError{Message: `invalid tags: tag "zone": value "zone/1" must not contain '/'`}, err)
	})
}

func TestValidateTags(t *testing.T) {
	tooManyValues := make([]string, _maxTagValues+1)
	for i := range tooManyValues {
		tooManyValues[i] = fmt.Sprintf("value-%d", i)
	}
	longKey := strings.Repeat("k", _maxTagKeyLength+1)
	longValue := strings.Repeat("v", _maxTagValueLength+1)

	tests := []struct {
		name    string
		tags    map[string][]string
		wantErr string
	}{
		{
			name: "when there are no tags, it accepts them",
			tags: nil,
		},
		{
			name: "when tags are valid, it accepts them",
			tags: map[string][]string{"tag-key": {"tag-value-1", "tag-value-2"}, "zone": {"ny51"}},
		},
		{
			name:    "when there are too many values across tags, it rejects them",
			tags:    map[string][]string{"zone": tooManyValues[:_maxTagValues], "region": tooManyValues[_maxTagValues:]},
			wantErr: fmt.Sprintf("heartbeat has %d tag values, which exceeds the maximum of %d", _maxTagValues+1, _maxTagValues),
		},
		{
			name:    "when a key is too long, it rejects them",
			tags:    map[string][]string{longKey: {"ny51"}},
			wantErr: fmt.Sprintf("a tag key has length %d, which exceeds the maximum of %d", len(longKey), _maxTagKeyLength),
		},
		{
			name:    "when a key is empty, it rejects them",
			tags:    map[string][]string{"": {"ny51"}},
			wantErr: `tag "": keys must not be empty`,
		},
		{
			name:    "when a key contains a path separator, it rejects them",
			tags:    map[string][]string{"zone/name": {"ny51"}},
			wantErr: `tag "zone/name": keys must not contain '/' or '='`,
		},
		{
			name:    "when a key contains '=', it rejects them",
			tags:    map[string][]string{"zone=a": {"ny51"}},
			wantErr: `tag "zone=a": keys must not contain '/' or '='`,
		},
		{
			name:    "when a tag has no values, it rejects them",
			tags:    map[string][]string{"zone": {}},
			wantErr: `tag "zone": must have at least one value`,
		},
		{
			name:    "when a value is too long, it rejects them",
			tags:    map[string][]string{"tag-key": {"tag-value-1", longValue}},
			wantErr: fmt.Sprintf(`tag "tag-key": a value has length %d, which exceeds the maximum of %d`, len(longValue), _maxTagValueLength),
		},
		{
			name:    "when a value is empty, it rejects them",
			tags:    map[string][]string{"tag-key": {"tag-value-1", ""}},
			wantErr: `tag "tag-key": values must not be empty`,
		},
		{
			name:    "when a value contains a path separator, it rejects them",
			tags:    map[string][]string{"tag-key": {"tag-value-1", "tag/value"}},
			wantErr: `tag "tag-key": value "tag/value" must not contain '/'`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTags(tt.tags)

			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

func TestValidateMetadata(t *testing.T) {
	// Helper function to generate metadata with N keys
	makeMetadataWithKeys := func(n int) map[string]string {
		metadata := make(map[string]string)
		for i := 0; i < n; i++ {
			metadata[string(rune('a'+i))] = "value"
		}
		return metadata
	}

	testCases := []struct {
		name           string
		metadata       map[string]string
		expectError    bool
		errorSubstring string
	}{
		{
			name: "ValidMetadata",
			metadata: map[string]string{
				"key1": "value1",
				"key2": "value2",
			},
			expectError: false,
		},
		{
			name:        "EmptyMetadata",
			metadata:    map[string]string{},
			expectError: false,
		},
		{
			name:        "NilMetadata",
			metadata:    nil,
			expectError: false,
		},
		{
			name:           "TooManyKeys",
			metadata:       makeMetadataWithKeys(_maxMetadataKeys + 1),
			expectError:    true,
			errorSubstring: "exceeds the maximum of 32",
		},
		{
			name:        "ExactlyMaxKeys",
			metadata:    makeMetadataWithKeys(_maxMetadataKeys),
			expectError: false,
		},
		{
			name: "KeyTooLong",
			metadata: map[string]string{
				string(make([]byte, _maxMetadataKeyLength+1)): "value",
			},
			expectError:    true,
			errorSubstring: "exceeds the maximum of 128",
		},
		{
			name: "KeyExactlyMaxLength",
			metadata: map[string]string{
				string(make([]byte, _maxMetadataKeyLength)): "value",
			},
			expectError: false,
		},
		{
			name: "ValueTooLarge",
			metadata: map[string]string{
				"key": string(make([]byte, _maxMetadataValueSize+1)),
			},
			expectError:    true,
			errorSubstring: "exceeds the maximum of 524288 bytes",
		},
		{
			name: "ValueExactlyMaxSize",
			metadata: map[string]string{
				"key": string(make([]byte, _maxMetadataValueSize)),
			},
			expectError: false,
		},
		{
			name: "MultipleValidationErrors",
			metadata: func() map[string]string {
				metadata := makeMetadataWithKeys(_maxMetadataKeys + 1)
				longKey := string(make([]byte, _maxMetadataKeyLength+1))
				metadata[longKey] = "value"
				return metadata
			}(),
			expectError:    true,
			errorSubstring: "exceeds the maximum of 32", // First validation error
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateMetadata(tc.metadata)
			if tc.expectError {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.errorSubstring)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestConvertResponse(t *testing.T) {
	testCases := []struct {
		name         string
		input        *store.AssignedState
		expectedResp *types.ExecutorHeartbeatResponse
	}{
		{
			name:  "Nil input",
			input: nil,
			expectedResp: &types.ExecutorHeartbeatResponse{
				ShardAssignments: make(map[string]*types.ShardAssignment),
				MigrationMode:    types.MigrationModeONBOARDED,
			},
		},
		{
			name: "Empty input",
			input: &store.AssignedState{
				AssignedShards: make(map[string]*types.ShardAssignment),
			},
			expectedResp: &types.ExecutorHeartbeatResponse{
				ShardAssignments: make(map[string]*types.ShardAssignment),
				MigrationMode:    types.MigrationModeONBOARDED,
			},
		},
		{
			name: "Populated input",
			input: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards("shard-1", "shard-2"),
			},
			expectedResp: &types.ExecutorHeartbeatResponse{
				ShardAssignments: makeReadyAssignedShards("shard-1", "shard-2"),
				MigrationMode:    types.MigrationModeONBOARDED,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// In Go, you can't initialize a map in a struct to nil directly,
			// so we handle the nil case for ShardAssignments separately for comparison.
			if tc.expectedResp.ShardAssignments == nil {
				tc.expectedResp.ShardAssignments = make(map[string]*types.ShardAssignment)
			}
			res := _convertResponse(tc.input, types.MigrationModeONBOARDED)

			// Ensure ShardAssignments is not nil for comparison purposes
			if res.ShardAssignments == nil {
				res.ShardAssignments = make(map[string]*types.ShardAssignment)
			}
			require.Equal(t, tc.expectedResp, res)
		})
	}
}

func TestFilterNewlyAssignedShardIDs(t *testing.T) {
	type testCase struct {
		name     string
		previous *store.HeartbeatState
		assigned *store.AssignedState
		expected []string
	}
	tests := []testCase{
		{
			name:     "nil previousHeartbeat returns all assigned",
			previous: nil,
			assigned: &store.AssignedState{
				AssignedShards: map[string]*types.ShardAssignment{
					"shard1": {},
					"shard2": {},
				},
			},
			expected: []string{"shard1", "shard2"},
		},
		{
			name: "no new assigned shards",
			previous: &store.HeartbeatState{
				ReportedShards: map[string]*types.ShardStatusReport{
					"shard1": {},
					"shard2": {},
				},
			},
			assigned: &store.AssignedState{
				AssignedShards: map[string]*types.ShardAssignment{
					"shard1": {},
					"shard2": {},
				},
			},
			expected: []string{},
		},
		{
			name: "some new assigned shards",
			previous: &store.HeartbeatState{
				ReportedShards: map[string]*types.ShardStatusReport{
					"shard1": {},
				},
			},
			assigned: &store.AssignedState{
				AssignedShards: map[string]*types.ShardAssignment{
					"shard1": {},
					"shard2": {},
					"shard3": {},
				},
			},
			expected: []string{"shard2", "shard3"},
		},
		{
			name: "empty assigned returns empty",
			previous: &store.HeartbeatState{
				ReportedShards: map[string]*types.ShardStatusReport{
					"shard1": {},
				},
			},
			assigned: &store.AssignedState{
				AssignedShards: map[string]*types.ShardAssignment{},
			},
			expected: []string{},
		},
		{
			name: "nil assignedState returns nil",
			previous: &store.HeartbeatState{
				ReportedShards: map[string]*types.ShardStatusReport{
					"shard1": {},
				},
			},
			assigned: nil,
			expected: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := filterNewlyAssignedShardIDs(tt.previous, tt.assigned)
			require.ElementsMatch(t, tt.expected, result)
		})
	}
}

func TestEmitShardAssignmentMetrics(t *testing.T) {
	heartbeatTime := time.Now().UTC()
	namespace := "test-namespace"
	shardID := "shard-1"
	emptyHeartbeatState := &store.HeartbeatState{ReportedShards: map[string]*types.ShardStatusReport{}}

	type expectHandoverMetric struct {
		Latency      time.Duration
		HandoverType types.HandoverType
	}

	type testCase struct {
		name              string
		previousHeartbeat *store.HeartbeatState
		assignedState     *store.AssignedState

		expectedDistributionLatency *time.Duration
		expectedHandoverLatencies   []*expectHandoverMetric
	}

	testCases := []testCase{
		{
			name:                        "no new assigned shards",
			previousHeartbeat:           &store.HeartbeatState{ReportedShards: map[string]*types.ShardStatusReport{shardID: {}}},
			assignedState:               &store.AssignedState{AssignedShards: makeReadyAssignedShards(shardID)},
			expectedDistributionLatency: nil,
			expectedHandoverLatencies:   nil,
		},
		{
			name:              "newly assigned shard with handover stats",
			previousHeartbeat: emptyHeartbeatState,
			assignedState: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards(shardID),
				LastUpdated:    heartbeatTime.Add(-10 * time.Second),
				ShardHandoverStats: map[string]store.ShardHandoverStats{
					shardID: {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-20 * time.Second),
						HandoverType:                      types.HandoverTypeGRACEFUL,
					},
				},
			},
			expectedDistributionLatency: common.Ptr(10 * time.Second),
			expectedHandoverLatencies:   []*expectHandoverMetric{{Latency: 20 * time.Second, HandoverType: types.HandoverTypeGRACEFUL}},
		},
		{
			name:              "one assigned shard with no handover stats",
			previousHeartbeat: emptyHeartbeatState,
			assignedState: &store.AssignedState{
				AssignedShards:     makeReadyAssignedShards(shardID),
				LastUpdated:        heartbeatTime.Add(-5 * time.Second),
				ShardHandoverStats: map[string]store.ShardHandoverStats{},
			},
			expectedDistributionLatency: common.Ptr(5 * time.Second),
			expectedHandoverLatencies:   nil,
		},
		{
			name:              "one assigned shard with nil handover stats",
			previousHeartbeat: emptyHeartbeatState,
			assignedState: &store.AssignedState{
				AssignedShards:     makeReadyAssignedShards(shardID),
				LastUpdated:        heartbeatTime.Add(-5 * time.Second),
				ShardHandoverStats: nil,
			},
			expectedDistributionLatency: common.Ptr(5 * time.Second),
			expectedHandoverLatencies:   nil,
		},
		{
			name:              "multiple newly assigned shards with handover stats",
			previousHeartbeat: emptyHeartbeatState,
			assignedState: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards("shard-1", "shard-2"),
				LastUpdated:    heartbeatTime.Add(-15 * time.Second),
				ShardHandoverStats: map[string]store.ShardHandoverStats{
					"shard-1": {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-25 * time.Second),
						HandoverType:                      types.HandoverTypeGRACEFUL,
					},
					"shard-2": {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-30 * time.Second),
						HandoverType:                      types.HandoverTypeEMERGENCY,
					},
				},
			},
			expectedDistributionLatency: common.Ptr(15 * time.Second),
			expectedHandoverLatencies: []*expectHandoverMetric{
				{Latency: 30 * time.Second, HandoverType: types.HandoverTypeGRACEFUL},
				{Latency: 25 * time.Second, HandoverType: types.HandoverTypeEMERGENCY},
			},
		},
		{
			name:              "multiple newly assigned shards with some handover stats",
			previousHeartbeat: emptyHeartbeatState,
			assignedState: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards("shard-1", "shard-2"),
				LastUpdated:    heartbeatTime.Add(-15 * time.Second),
				ShardHandoverStats: map[string]store.ShardHandoverStats{
					"shard-1": {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-25 * time.Second),
						HandoverType:                      types.HandoverTypeGRACEFUL,
					},
				},
			},
			expectedDistributionLatency: common.Ptr(15 * time.Second),
			expectedHandoverLatencies:   []*expectHandoverMetric{{Latency: 25 * time.Second, HandoverType: types.HandoverTypeGRACEFUL}},
		},
		{
			name:              "multiple newly assigned shards without handover stats",
			previousHeartbeat: emptyHeartbeatState,
			assignedState: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards("shard-1", "shard-2"),
				LastUpdated:    heartbeatTime.Add(-15 * time.Second),
			},
			expectedDistributionLatency: common.Ptr(15 * time.Second),
			expectedHandoverLatencies:   nil,
		},
		{
			name:              "nil handover stats with new assigned shard",
			previousHeartbeat: emptyHeartbeatState,
			assignedState: &store.AssignedState{
				AssignedShards:     makeReadyAssignedShards(shardID),
				LastUpdated:        heartbeatTime.Add(-5 * time.Second),
				ShardHandoverStats: nil,
			},
			expectedDistributionLatency: common.Ptr(5 * time.Second),
			expectedHandoverLatencies:   nil,
		},
		{
			name: "newly assigned shard with previous heartbeat containing reported shards",
			previousHeartbeat: &store.HeartbeatState{
				ReportedShards: map[string]*types.ShardStatusReport{
					"shard-2": {},
				},
			},
			assignedState: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards("shard-1", "shard-2"),
				LastUpdated:    heartbeatTime.Add(-8 * time.Second),
				ShardHandoverStats: map[string]store.ShardHandoverStats{
					"shard-1": {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-18 * time.Second),
						HandoverType:                      types.HandoverTypeGRACEFUL,
					},
				},
			},
			expectedDistributionLatency: common.Ptr(8 * time.Second),
			expectedHandoverLatencies:   []*expectHandoverMetric{{Latency: 18 * time.Second, HandoverType: types.HandoverTypeGRACEFUL}},
		},
		{
			name: "multiple new assigned shards, previous heartbeat contains some",
			previousHeartbeat: &store.HeartbeatState{
				ReportedShards: map[string]*types.ShardStatusReport{
					"shard-2": {},
				},
			},
			assignedState: &store.AssignedState{
				AssignedShards: map[string]*types.ShardAssignment{
					"shard-1": {Status: types.AssignmentStatusREADY},
					"shard-2": {Status: types.AssignmentStatusREADY},
					"shard-3": {Status: types.AssignmentStatusREADY},
				},
				LastUpdated: heartbeatTime.Add(-12 * time.Second),
				ShardHandoverStats: map[string]store.ShardHandoverStats{
					"shard-1": {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-22 * time.Second),
						HandoverType:                      types.HandoverTypeGRACEFUL,
					},
					"shard-3": {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-30 * time.Second),
						HandoverType:                      types.HandoverTypeEMERGENCY,
					},
				},
			},
			expectedDistributionLatency: common.Ptr(12 * time.Second),
			expectedHandoverLatencies: []*expectHandoverMetric{
				{Latency: 22 * time.Second, HandoverType: types.HandoverTypeGRACEFUL},
				{Latency: 30 * time.Second, HandoverType: types.HandoverTypeEMERGENCY},
			},
		},
		{
			name: "assignment updated after previous heartbeat",
			previousHeartbeat: &store.HeartbeatState{
				LastHeartbeat:  heartbeatTime.Add(-30 * time.Second),
				ReportedShards: map[string]*types.ShardStatusReport{},
			},
			assignedState: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards(shardID),
				LastUpdated:    heartbeatTime.Add(-10 * time.Second),
				ShardHandoverStats: map[string]store.ShardHandoverStats{
					shardID: {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-20 * time.Second),
						HandoverType:                      types.HandoverTypeEMERGENCY,
					},
				},
			},
			expectedDistributionLatency: common.Ptr(10 * time.Second),
			expectedHandoverLatencies:   []*expectHandoverMetric{{Latency: 20 * time.Second, HandoverType: types.HandoverTypeEMERGENCY}},
		},
		{
			name: "assignment unchanged since previous heartbeat",
			previousHeartbeat: &store.HeartbeatState{
				LastHeartbeat:  heartbeatTime.Add(-10 * time.Millisecond),
				ReportedShards: map[string]*types.ShardStatusReport{},
			},
			assignedState: &store.AssignedState{
				AssignedShards: makeReadyAssignedShards(shardID),
				LastUpdated:    heartbeatTime.Add(-6 * time.Hour),
				ShardHandoverStats: map[string]store.ShardHandoverStats{
					shardID: {
						PreviousExecutorLastHeartbeatTime: heartbeatTime.Add(-6 * time.Hour),
						HandoverType:                      types.HandoverTypeEMERGENCY,
					},
				},
			},
			expectedDistributionLatency: nil,
			expectedHandoverLatencies:   nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			metricsClient := metrics.NewMockClient(ctrl)
			metricsScope := metrics.NewMockScope(ctrl)

			if tc.expectedDistributionLatency != nil {
				metricsClient.EXPECT().Scope(metrics.ShardDistributorHeartbeatScope).Return(metricsScope).Times(1)
				metricsScope.EXPECT().Tagged(metrics.NamespaceTag(namespace)).Return(metricsScope).Times(1)
				metricsScope.EXPECT().RecordHistogramDuration(metrics.ShardDistributorShardAssignmentDistributionLatency, *tc.expectedDistributionLatency).Times(1)
			}

			if tc.expectedHandoverLatencies != nil {
				for _, expected := range tc.expectedHandoverLatencies {
					metricsScope.EXPECT().Tagged(metrics.HandoverTypeTag(expected.HandoverType.String())).Return(metricsScope).AnyTimes()
					metricsScope.EXPECT().RecordHistogramDuration(metrics.ShardDistributorShardHandoverLatency, expected.Latency).Times(1)
				}
			}

			exec := &executor{metricsClient: metricsClient, logger: testlogger.New(t)}
			exec.emitShardAssignmentMetrics(namespace, heartbeatTime, tc.previousHeartbeat, tc.assignedState)
		})
	}
}

// Only the range namespace reads mockCache, so tests of the fixed namespace can pass nil.
func newTestExecutorNamespaces(t *testing.T, mockCache *cache.MockShardCache) *manager.Manager {
	t.Helper()
	cfg := config.ShardDistribution{
		Namespaces: []config.Namespace{
			{Name: "test-namespace", Type: config.NamespaceTypeFixed, ShardNum: 1},
			{Name: "test-namespace-range", Type: config.NamespaceTypeRange},
		},
	}
	return newTestManager(t, cfg, mockCache)
}

func newTestExecutorHandler(t *testing.T, storage store.Store, timeSource clock.TimeSource) Executor {
	t.Helper()
	return NewExecutorHandler(
		testlogger.New(t),
		newTestExecutorNamespaces(t, nil),
		storage,
		timeSource,
		newTestShardDistributorConfig(config.LoadBalancingModeNAIVE),
		metrics.NoopClient,
	)
}

// makeReadyAssignedShards is a helper function to create a map of shard assignments with READY status.
func makeReadyAssignedShards(shardIDs ...string) map[string]*types.ShardAssignment {
	return makeAssignedShards(types.AssignmentStatusREADY, shardIDs...)
}

// makeAssignedShards is a helper function to create a map of shard assignments with the given status.
func makeAssignedShards(status types.AssignmentStatus, shardIDs ...string) map[string]*types.ShardAssignment {
	assignedShards := make(map[string]*types.ShardAssignment)
	for _, shardID := range shardIDs {
		assignedShards[shardID] = &types.ShardAssignment{Status: status}
	}
	return assignedShards
}
