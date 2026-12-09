package assignment

import (
	"fmt"
	"maps"
	"slices"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/store"
)

// Distribution is which executor holds which shards in a namespace. A shard belongs to one executor
// or to none. An executor can be part of the distribution without holding any shards, so that planning
// can give it some.
type Distribution struct {
	shardsByExecutor map[string]map[string]struct{}
	// ownerByShard indexes shardsByExecutor by shard. Every method that changes one changes the other.
	ownerByShard map[string]string
}

// DistributionReader is a Distribution that the receiver can only read. Clone returns a copy it can change.
type DistributionReader interface {
	Executors() []string
	HasExecutor(executorID string) bool
	ShardsOf(executorID string) []string
	ShardCountOf(executorID string) int
	AssignedShardCount() int
	OwnerOf(shardID string) (string, bool)
	Clone() *Distribution
}

type Move struct {
	ShardID string
	From    string
	To      string
}

func NewDistribution() *Distribution {
	return &Distribution{
		shardsByExecutor: make(map[string]map[string]struct{}),
		ownerByShard:     make(map[string]string),
	}
}

// DistributionFromAssignedStates includes every executor with an assigned state, also when it holds no shards.
func DistributionFromAssignedStates(assignedStates map[string]store.AssignedState) *Distribution {
	distribution := NewDistribution()
	for executorID, assignedState := range assignedStates {
		distribution.AddExecutor(executorID)
		for shardID := range assignedState.AssignedShards {
			distribution.Assign(shardID, executorID)
		}
	}
	return distribution
}

func DistributionFromShardsByExecutor(shardsByExecutor map[string][]string) *Distribution {
	distribution := NewDistribution()
	for executorID, shardIDs := range shardsByExecutor {
		distribution.AddExecutor(executorID)
		for _, shardID := range shardIDs {
			distribution.Assign(shardID, executorID)
		}
	}
	return distribution
}

func (d *Distribution) Clone() *Distribution {
	clone := &Distribution{
		shardsByExecutor: make(map[string]map[string]struct{}, len(d.shardsByExecutor)),
		ownerByShard:     maps.Clone(d.ownerByShard),
	}
	for executorID, shards := range d.shardsByExecutor {
		clone.shardsByExecutor[executorID] = maps.Clone(shards)
	}
	return clone
}

// Executors returns the IDs of the executors in the distribution, in no particular order.
func (d *Distribution) Executors() []string {
	return slices.Collect(maps.Keys(d.shardsByExecutor))
}

func (d *Distribution) HasExecutor(executorID string) bool {
	_, ok := d.shardsByExecutor[executorID]
	return ok
}

// ShardsOf returns the shards the executor holds, in no particular order. It is empty for an executor
// that is not part of the distribution.
func (d *Distribution) ShardsOf(executorID string) []string {
	shards := d.shardsByExecutor[executorID]
	shardIDs := make([]string, 0, len(shards))
	for shardID := range shards {
		shardIDs = append(shardIDs, shardID)
	}
	return shardIDs
}

func (d *Distribution) ShardCountOf(executorID string) int {
	return len(d.shardsByExecutor[executorID])
}

func (d *Distribution) AssignedShardCount() int {
	return len(d.ownerByShard)
}

func (d *Distribution) OwnerOf(shardID string) (string, bool) {
	owner, ok := d.ownerByShard[shardID]
	return owner, ok
}

func (d *Distribution) AddExecutor(executorID string) {
	if _, ok := d.shardsByExecutor[executorID]; !ok {
		d.shardsByExecutor[executorID] = make(map[string]struct{})
	}
}

// Assign makes the executor the owner of the shard, and adds the executor if it is not part of the
// distribution yet. The shard's previous owner, if any, no longer holds it.
func (d *Distribution) Assign(shardID, executorID string) {
	d.Unassign(shardID)
	d.AddExecutor(executorID)
	d.shardsByExecutor[executorID][shardID] = struct{}{}
	d.ownerByShard[shardID] = executorID
}

func (d *Distribution) Unassign(shardID string) {
	owner, ok := d.ownerByShard[shardID]
	if !ok {
		return
	}
	delete(d.shardsByExecutor[owner], shardID)
	delete(d.ownerByShard, shardID)
}

// ApplyMove moves the shard to move.To. It returns an error and changes nothing if move.From does not
// hold the shard.
func (d *Distribution) ApplyMove(move Move) error {
	if owner, ok := d.ownerByShard[move.ShardID]; !ok || owner != move.From {
		return fmt.Errorf("shard %s not found in source executor %s", move.ShardID, move.From)
	}
	d.Assign(move.ShardID, move.To)
	return nil
}
