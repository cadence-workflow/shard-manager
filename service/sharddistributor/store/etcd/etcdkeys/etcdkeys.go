package etcdkeys

import (
	"errors"
	"fmt"
	"strings"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/hostname"
)

// BuildNamespacePrefix constructs the etcd key prefix for a given namespace.
// result: <prefix>/<namespace>/
func BuildNamespacePrefix(prefix, namespace string) string {
	return fmt.Sprintf("%s/%s/", prefix, namespace)
}

// BuildExecutorsPrefix constructs the etcd key prefix for executors within a given namespace.
// result: <prefix>/<namespace>/executors/
func BuildExecutorsPrefix(prefix, namespace string) string {
	return fmt.Sprintf("%sexecutors/", BuildNamespacePrefix(prefix, namespace))
}

// BuildExecutorIDPrefix constructs the etcd key prefix for a specific executor within a namespace.
// result: <prefix>/<namespace>/executors/<executorID>/
func BuildExecutorIDPrefix(prefix, namespace, executorID string) string {
	return fmt.Sprintf("%s%s/", BuildExecutorsPrefix(prefix, namespace), executorID)
}

// ExecutorKeyType represents the allowed executor-level key types in etcd.
// Use BuildExecutorKey to construct keys of these types.
type ExecutorKeyType string

const (
	ExecutorHeartbeatKey       ExecutorKeyType = "heartbeat"
	ExecutorStatusKey          ExecutorKeyType = "status"
	ExecutorReportedShardsKey  ExecutorKeyType = "reported_shards"
	ExecutorAssignedStateKey   ExecutorKeyType = "assigned_state"
	ExecutorMetadataKey        ExecutorKeyType = "metadata"
	ExecutorShardStatisticsKey ExecutorKeyType = "statistics"
	ExecutorHostMetadataKey    ExecutorKeyType = "host_metadata"
	ExecutorTagsKey            ExecutorKeyType = "tags"
)

// BuildExecutorKey constructs the etcd key for a specific executor and key type.
// result: <prefix>/<namespace>/executors/<executorID>/<keyType>
func BuildExecutorKey(prefix, namespace, executorID string, keyType ExecutorKeyType) string {
	return fmt.Sprintf("%s%s", BuildExecutorIDPrefix(prefix, namespace, executorID), keyType)
}

// ParseExecutorKey extracts the executor ID and key type from an etcd key.
// Unknown key types are returned as-is
// It errors only when the key is not under the executor prefix or
// does not match executorID/keyType.
// Expected format of key: <prefix>/<namespace>/executors/<executorID>/<keyType>
func ParseExecutorKey(prefix, namespace, key string) (executorID string, keyType ExecutorKeyType, err error) {
	prefix = BuildExecutorsPrefix(prefix, namespace)
	if !strings.HasPrefix(key, prefix) {
		return "", "", fmt.Errorf("key '%s' does not have expected prefix '%s'", key, prefix)
	}
	remainder := strings.TrimPrefix(key, prefix)
	parts := strings.Split(remainder, "/")
	if len(parts) < 2 {
		return "", "", fmt.Errorf("unexpected key format: %s", key)
	}
	// For metadata keys, the format is: executorID/metadata/metadataKey
	// For other keys, the format is: executorID/keyType
	// We return executorID and the first keyType (e.g., "metadata")
	if len(parts) > 2 && ExecutorKeyType(parts[1]) == ExecutorMetadataKey {
		// This is a metadata key, return "metadata" as the keyType
		return parts[0], ExecutorMetadataKey, nil
	}
	if len(parts) != 2 {
		return "", "", fmt.Errorf("unexpected key format: %s", key)
	}
	return parts[0], ExecutorKeyType(parts[1]), nil
}

// BuildMetadataKey constructs the etcd key for a specific metadata entry of an executor.
// result: <prefix>/<namespace>/executors/<executorID>/metadata/<metadataKey>
func BuildMetadataKey(prefix string, namespace, executorID, metadataKey string) string {
	return fmt.Sprintf("%s/%s", BuildExecutorKey(prefix, namespace, executorID, ExecutorMetadataKey), metadataKey)
}

// AssignmentVersionsDir holds the assignment version keys. It sits beside the namespace prefixes and
// starts with an underscore, which namespace names may not.
const AssignmentVersionsDir = "_assignment_versions"

// BuildAssignmentVersionKey constructs the etcd key touched by every write that changes assignments,
// drained shards or executor metadata. Its mod revision versions that state, including deletes.
// It lives outside the namespace prefix, so a namespace reset can delete the prefix and touch it atomically.
// Result: <prefix>/_assignment_versions/<namespace>
func BuildAssignmentVersionKey(prefix, namespace string) string {
	return fmt.Sprintf("%s/%s/%s", prefix, AssignmentVersionsDir, namespace)
}

// BuildDrainedShardsPrefix constructs the etcd key prefix for drained shards within a given namespace.
// Drained shards live in their own keyspace, a sibling of executors/, so draining and undraining a
// shard is a single atomic put or delete.
// Result: <prefix>/<namespace>/drained_shards/
func BuildDrainedShardsPrefix(prefix, namespace string) string {
	return fmt.Sprintf("%sdrained_shards/", BuildNamespacePrefix(prefix, namespace))
}

// BuildDrainedShardKey constructs the etcd key marking a single shard as drained.
// The value stored at this key is empty; the presence of the key is the entire signal.
// Result: <prefix>/<namespace>/drained_shards/<shardID>
func BuildDrainedShardKey(prefix, namespace, shardID string) string {
	return fmt.Sprintf("%s%s", BuildDrainedShardsPrefix(prefix, namespace), shardID)
}

// ValidateShardID rejects shard IDs that cannot survive a key round trip
func ValidateShardID(shardID string) error {
	if shardID == "" {
		return errors.New("shard ID must not be empty")
	}
	if strings.Contains(shardID, "/") {
		return fmt.Errorf("shard ID '%s' must not contain '/'", shardID)
	}
	return nil
}

// ParseDrainedShardKey extracts the shard ID from a drained-shard etcd key.
// Expected format: <prefix>/<namespace>/drained_shards/<shardID>
func ParseDrainedShardKey(prefix, namespace, key string) (shardID string, err error) {
	drainedPrefix := BuildDrainedShardsPrefix(prefix, namespace)
	if !strings.HasPrefix(key, drainedPrefix) {
		return "", fmt.Errorf("key '%s' does not have expected drained shards prefix '%s'", key, drainedPrefix)
	}
	shardID = strings.TrimPrefix(key, drainedPrefix)
	if err := ValidateShardID(shardID); err != nil {
		return "", fmt.Errorf("unexpected drained shard key format '%s': %w", key, err)
	}
	return shardID, nil
}

// BuildDrainedHostsPrefix constructs the etcd key prefix for drained hosts within a given namespace
// Expected format: <prefix>/<namespace>/drained_hosts/
func BuildDrainedHostsPrefix(prefix, namespace string) string {
	return fmt.Sprintf("%sdrained_hosts/", BuildNamespacePrefix(prefix, namespace))
}

// BuildDrainedHostKey constructs the etcd key marking a single host as drained
// Expected format: <prefix>/<namespace>/drained_hosts/<hostname>
func BuildDrainedHostKey(prefix, namespace, hostname string) string {
	return fmt.Sprintf("%s%s", BuildDrainedHostsPrefix(prefix, namespace), hostname)
}

// ParseDrainedHostKey extracts the hostname from a drained-host etcd key.
// Expected format: <prefix>/<namespace>/drained_hosts/<hostname>
func ParseDrainedHostKey(prefix, namespace, key string) (string, error) {
	drainedPrefix := BuildDrainedHostsPrefix(prefix, namespace)
	if !strings.HasPrefix(key, drainedPrefix) {
		return "", fmt.Errorf("key '%s' does not have expected drained hosts prefix '%s'", key, drainedPrefix)
	}
	parsed := strings.TrimPrefix(key, drainedPrefix)
	if err := hostname.Validate(parsed); err != nil {
		return "", fmt.Errorf("unexpected drained host key format '%s': %w", key, err)
	}
	return parsed, nil
}

// BuildRangesPrefix constructs the etcd key prefix for range assignments within
// a given namespace.
// Expected format: <prefix>/<namespace>/ranges/
func BuildRangesPrefix(prefix, namespace string) string {
	return fmt.Sprintf("%sranges/", BuildNamespacePrefix(prefix, namespace))
}

// BuildRangeKey constructs the etcd key for a single range assignment.
// It does not validate rangeID; callers must validate it with ValidateRangeID.
// Expected format: <prefix>/<namespace>/ranges/<rangeID>
func BuildRangeKey(prefix, namespace, rangeID string) string {
	return fmt.Sprintf("%s%s", BuildRangesPrefix(prefix, namespace), rangeID)
}

// ValidateRangeID rejects range IDs that cannot survive a key round trip.
func ValidateRangeID(rangeID string) error {
	if rangeID == "" {
		return errors.New("range ID must not be empty")
	}
	if strings.Contains(rangeID, "/") {
		return fmt.Errorf("range ID '%s' must not contain '/'", rangeID)
	}
	return nil
}

// ParseRangeKey extracts the range ID from a range etcd key.
// Expected format: <prefix>/<namespace>/ranges/<rangeID>
func ParseRangeKey(prefix, namespace, key string) (string, error) {
	rangesPrefix := BuildRangesPrefix(prefix, namespace)
	if !strings.HasPrefix(key, rangesPrefix) {
		return "", fmt.Errorf("key '%s' does not have expected ranges prefix '%s'", key, rangesPrefix)
	}
	rangeID := strings.TrimPrefix(key, rangesPrefix)
	if err := ValidateRangeID(rangeID); err != nil {
		return "", fmt.Errorf("unexpected range key format '%s': %w", key, err)
	}
	return rangeID, nil
}
