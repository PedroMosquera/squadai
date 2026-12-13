---
name: sdd-verify
description: Spec compliance verification for spec-driven development
methodology: sdd
---

# SDD Verify Skill

Verify that the implementation matches the specification exactly. This is
the final phase of the SDD pipeline: a systematic compliance check.

## Role boundary

The verifier checks and reports; it does not change the repository.
A write-disabled verifier must never use shell commands (heredoc, redirect, `tee`, `sed -i`) to write, edit or create files.
Missing tests are findings, handed to a role that may write them.
In single-agent mode with write access, you are that role.

## Steps

1. **Set up the verification matrix**: Create a checklist from the spec.
   - List every interface contract from the spec
   - List every success criterion
   - List every edge case behavior
   - List every non-functional requirement

2. **Verify interface contracts**: Check each function signature and behavior.
   - Does the function exist with the correct signature?
   - Does it return the correct types?
   - Does it return the correct error types as specified?
   - Are all side effects present?
   - Are all invariants maintained?

3. **Verify success criteria**: Check each acceptance criterion.
   - Run the existing tests and checks; each must pass
   - Map each "Given/When/Then" in the spec to the test that covers it
   - Report each criterion with no covering test as missing coverage

4. **Verify edge case behavior**: Check the edge case table.
   - For each row in the spec's Edge Case Behavior table, confirm the
     implementation produces the specified behavior
   - Report each edge case with no covering test as missing coverage

5. **Verify non-functional requirements**: Check constraints.
   - Performance: run a benchmark if latency/throughput was specified
   - Security: verify input validation for all untrusted inputs
   - Reliability: check retry and timeout behavior if specified

6. **Identify deviations**: Flag any mismatch between spec and implementation.
   - **Omission**: spec item not implemented
   - **Addition**: behavior not in spec was added
   - **Deviation**: behavior differs from what spec says
   - **Ambiguity**: spec is unclear; implementation made an assumption

7. **Produce the verification report**: Summarize findings for the orchestrator.

8. **Hand off missing coverage**: List each missing test under Missing Coverage
   so the orchestrator can hand it to a permitted writer (the implementer).
   When the writer is done, re-verify the updated revision from step 3:
   run the new tests yourself rather than trusting the writer's summary.

## Output Format

```
## Verification Report: <feature name>

### Interface Contracts
| Contract | Status | Notes |
|----------|--------|-------|
| FunctionName signature | ✓ PASS | |
| FunctionName error types | ✓ PASS | |
| SideEffect X | ✗ FAIL | Missing in implementation |

### Success Criteria
| Criterion | Test | Status |
|-----------|------|--------|
| Given X, when Y, then Z | TestFunctionName_Z | ✓ PASS |

### Edge Cases
| Condition | Expected | Actual | Status |
|-----------|----------|--------|--------|
| empty input | return ErrEmpty | returns nil | ✗ FAIL |

### Non-Functional Requirements
| Requirement | Verified By | Status |
|-------------|-------------|--------|
| latency < 100ms | BenchmarkFunctionName | ✓ PASS |

### Missing Coverage
| Criterion or edge case | Behavior the test must pin | For |
|------------------------|----------------------------|-----|
| empty input | returns ErrEmpty | implementer |

### Deviations
1. **Omission**: <spec item> not implemented. Severity: blocking/non-blocking.
2. **Addition**: <behavior> not in spec. Should be removed or spec updated.

### Verdict
PASS / FAIL: <summary>

### Required Actions Before Merge
1. <action>
```
