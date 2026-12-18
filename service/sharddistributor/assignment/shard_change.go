package assignment

// shardChange moves one shard from its current owner to its planned owner. from is empty when the shard has
// no owner, and to is empty when the plan has no owner for it, as for a drained shard.
type shardChange struct {
	shardID string
	from    string
	to      string
}

func (c shardChange) applyTo(distribution *Distribution) {
	if c.to == "" {
		distribution.unassign(c.shardID)
		return
	}
	distribution.Assign(c.shardID, c.to)
}

func (c shardChange) affectedExecutors() []string {
	var affectedExecutors []string
	if c.from != "" {
		affectedExecutors = append(affectedExecutors, c.from)
	}
	if c.to != "" {
		affectedExecutors = append(affectedExecutors, c.to)
	}
	return affectedExecutors
}
