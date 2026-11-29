package github

import (
	"strings"
	"sync"
)

// PriorityManager manages repository ordering weights and pause states, persisted to JSON.
type PriorityManager struct {
	filePath string
	mu       sync.RWMutex
	priority []string
	paused   map[string]bool
}

// NewPriorityManager loads or creates a priority manager file.
func NewPriorityManager(filePath string, initialPriority, initialPaused []string) (*PriorityManager, error) {
	pm := &PriorityManager{
		filePath: filePath,
		priority: make([]string, 0),
		paused:   make(map[string]bool),
	}

	for _, p := range initialPriority {
		if strings.TrimSpace(p) != "" {
			pm.priority = append(pm.priority, strings.TrimSpace(p))
		}
	}
	for _, p := range initialPaused {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			pm.paused[trimmed] = true
			pm.paused[strings.ToLower(trimmed)] = true
		}
	}

	if filePath != "" {
		_ = pm.Load()
	}

	return pm, nil
}

// IsPaused reports whether repo is currently paused from runner allocation.
func (pm *PriorityManager) IsPaused(repo string) bool {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.paused[repo] || pm.paused[strings.ToLower(repo)]
}

// SortRepos reorders repos so that priority repos appear first in priority order.
func (pm *PriorityManager) SortRepos(repos []string) []string {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	prioMap := make(map[string]int)
	for idx, name := range pm.priority {
		prioMap[name] = idx
		prioMap[strings.ToLower(name)] = idx
	}

	result := make([]string, len(repos))
	copy(result, repos)

	for i := range result {
		for j := i + 1; j < len(result); j++ {
			p1, ok1 := prioMap[result[i]]
			if !ok1 {
				p1, ok1 = prioMap[strings.ToLower(result[i])]
			}
			p2, ok2 := prioMap[result[j]]
			if !ok2 {
				p2, ok2 = prioMap[strings.ToLower(result[j])]
			}

			if ok1 && ok2 {
				if p2 < p1 {
					result[i], result[j] = result[j], result[i]
				}
			} else if !ok1 && ok2 {
				result[i], result[j] = result[j], result[i]
			}
		}
	}
	return result
}

// GetState returns current priority and paused repository slices.
func (pm *PriorityManager) GetState() ([]string, []string) {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	prio := make([]string, len(pm.priority))
	copy(prio, pm.priority)

	paused := make([]string, 0, len(pm.paused))
	for p := range pm.paused {
		paused = append(paused, p)
	}
	return prio, paused
}

// MergeDiscovered appends discovered repositories to the priority list if not already present.
func (pm *PriorityManager) MergeDiscovered(discovered []string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	seen := make(map[string]bool)
	for _, p := range pm.priority {
		seen[strings.ToLower(p)] = true
	}

	for _, d := range discovered {
		clean := strings.TrimSpace(d)
		if clean != "" && !seen[strings.ToLower(clean)] {
			seen[strings.ToLower(clean)] = true
			pm.priority = append(pm.priority, clean)
		}
	}
}

// Boost moves repo to the front of the priority list (Rank #1) and unpauses it if paused.
func (pm *PriorityManager) Boost(repo string) error {
	clean := strings.TrimSpace(repo)
	if clean == "" {
		return nil
	}
	pm.mu.Lock()
	newPrio := []string{clean}
	for _, p := range pm.priority {
		if !strings.EqualFold(p, clean) {
			newPrio = append(newPrio, p)
		}
	}
	pm.priority = newPrio
	delete(pm.paused, clean)
	delete(pm.paused, strings.ToLower(clean))
	pm.mu.Unlock()
	return pm.Save()
}
