# 0191: the run total follows the temperature, within the owner's ceiling

- **Source:** owner, DR-083 question 3 (A), 2026-12-24
- **Status:** Accepted

## Decision

The ceiling is the owner's cap (20). The script lowers the total by 2 when the last hour's median temperature exceeds 90 °C, and raises it by 2, back towards the ceiling, after four hours under 85 °C. The total never drops below the sum of the floors. Lowering only stops new admissions.
