## 1. Implementation
- [x] Separate parser and execution results and isolate rejected rows without blocking the worker or subsequent admissions.
- [x] Expose native inbox state to authenticated operators.
- [x] Distinguish unknown mutation targets from conflicting or unavailable evidence.
- [x] Exercise replay, concurrent traffic, restarts, failure injection and recovery in isolated PostgreSQL.
- [x] Verify completed self-device sync without creating or replacing SDK records.
- [x] Join the reader between handoffs on normal shutdown without masking lease loss.
