package postgres

// Region names the region where the store keeps its data.
func (s *SessionLog) Region() string { return s.db.region }

// Region names the region where the store keeps its data.
func (s *Runs) Region() string { return s.db.region }

// Region names the region where the store keeps its data.
func (s *Checkpoints) Region() string { return s.db.region }

// Region names the region where the store keeps its data.
func (s *Outputs) Region() string { return s.db.region }

// Region names the region where the store keeps its data.
func (s *EventLog) Region() string { return s.db.region }

// Region names the region where the store keeps its data.
func (s *Notes) Region() string { return s.db.region }

// Region names the region where the store keeps its data.
func (s *AuditLog) Region() string { return s.db.region }

// Region names the region where the store keeps its data.
func (s *Journal) Region() string { return s.db.region }
