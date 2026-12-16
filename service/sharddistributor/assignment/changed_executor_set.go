package assignment

import (
	"slices"
)

// changedExecutorSet holds the executors a step changes, at most maxChangedExecutors.
type changedExecutorSet struct {
	executorIDs         map[string]struct{}
	maxChangedExecutors int
}

// tryAdd adds the executors only if they all fit, and returns whether they did.
func (s *changedExecutorSet) tryAdd(executorIDs ...string) bool {
	executorsAfterAdd := len(s.executorIDs)
	for _, executorID := range executorIDs {
		if _, alreadyAdded := s.executorIDs[executorID]; !alreadyAdded {
			executorsAfterAdd++
		}
	}
	if executorsAfterAdd > s.maxChangedExecutors {
		return false
	}
	for _, executorID := range executorIDs {
		s.executorIDs[executorID] = struct{}{}
	}
	return true
}

func (s *changedExecutorSet) without(excludedExecutorIDs []string) []string {
	var remainingExecutorIDs []string
	for executorID := range s.executorIDs {
		isExcluded := slices.Contains(excludedExecutorIDs, executorID)
		if !isExcluded {
			remainingExecutorIDs = append(remainingExecutorIDs, executorID)
		}
	}
	return remainingExecutorIDs
}
