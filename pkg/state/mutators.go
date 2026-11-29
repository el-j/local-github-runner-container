package state

// AppendLog adds a message to the in-memory circular log buffer and emits an SSE log event.
func (s *State) AppendLog(message string) {
	s.mu.Lock()
	entry := LogEntry{
		Timestamp: newTimestamp(),
		Message:   message,
	}
	s.logs = append(s.logs, entry)
	s.logs = s.logs[max(len(s.logs)-s.maxLogs, 0):]
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "log", Data: entry})
}

// GetLogs returns a copy of current log buffer entries.
func (s *State) GetLogs() []LogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]LogEntry, len(s.logs))
	copy(result, s.logs)
	return result
}

// SetRepoPriority updates priority steering order and paused repositories.
func (s *State) SetRepoPriority(priority []string, paused []string) {
	s.mu.Lock()
	s.repoPriority = make([]string, len(priority))
	copy(s.repoPriority, priority)
	s.pausedRepos = make([]string, len(paused))
	copy(s.pausedRepos, paused)
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// UpdateFleet updates the runner list and queued jobs, triggering an SSE state broadcast.
func (s *State) UpdateFleet(runners []RunnerInfo, jobs []QueuedJob) {
	s.mu.Lock()
	s.runners = make([]RunnerInfo, len(runners))
	copy(s.runners, runners)
	s.queuedJobs = make([]QueuedJob, len(jobs))
	copy(s.queuedJobs, jobs)
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// SetAutoscalerStatus updates the engine status string (e.g. running, paused, stopped).
func (s *State) SetAutoscalerStatus(status string) {
	s.mu.Lock()
	s.autoscalerStatus = status
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// SetMaxRunners dynamically updates the configured max runners slot capacity.
func (s *State) SetMaxRunners(max int) {
	s.mu.Lock()
	s.maxRunners = max
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// SetPlatformLimits updates the configured capacity limits for non-Linux platforms.
func (s *State) SetPlatformLimits(maxMacOS, maxWindows int) {
	s.mu.Lock()
	s.maxRunnersMacOS = maxMacOS
	s.maxRunnersWindows = maxWindows
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// SetPlatformDrivers updates the mapping of configured platform drivers.
func (s *State) SetPlatformDrivers(drivers map[string]string) {
	s.mu.Lock()
	s.platformDrivers = make(map[string]string, len(drivers))
	for k, v := range drivers {
		s.platformDrivers[k] = v
	}
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// SetRateLimit sets the remaining and limit counts for GitHub API calls.
func (s *State) SetRateLimit(remaining *int, limit *int) {
	s.mu.Lock()
	s.rateLimitRemaining = remaining
	s.rateLimitLimit = limit
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// SetActionsBilling updates the GitHub Actions billing usage statistics.
func (s *State) SetActionsBilling(billing *ActionsBilling) {
	s.mu.Lock()
	s.actionsBilling = billing
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// RemoveRunner removes a single runner by ID or Name and broadcasts state.
func (s *State) RemoveRunner(idOrName string) {
	if idOrName == "" {
		return
	}
	s.mu.Lock()
	filtered := make([]RunnerInfo, 0, len(s.runners))
	for _, r := range s.runners {
		if r.ID != idOrName && r.Name != idOrName {
			filtered = append(filtered, r)
		}
	}
	s.runners = filtered
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}

// RemoveRunners removes multiple runners by ID or Name and broadcasts state.
func (s *State) RemoveRunners(idOrNames []string) {
	if len(idOrNames) == 0 {
		return
	}
	lookup := make(map[string]bool, len(idOrNames))
	for _, id := range idOrNames {
		if id != "" {
			lookup[id] = true
		}
	}
	s.mu.Lock()
	filtered := make([]RunnerInfo, 0, len(s.runners))
	for _, r := range s.runners {
		if !lookup[r.ID] && !lookup[r.Name] {
			filtered = append(filtered, r)
		}
	}
	s.runners = filtered
	s.mu.Unlock()

	s.broker.Broadcast(Event{Type: "state", Data: s.GetSnapshot()})
}
