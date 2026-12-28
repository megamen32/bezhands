# BezHands through OpenCode: GLM 5.3 Flash

[Run 52242365013](https://github.com/megamen32/bezhands/actions/runs/52242365013), artifact `18028107837`, built at `deae774`. Its parent is `4b105cb` (release/1279); the build commit changes only the workflow and changelog. The same client was used throughout. The second node adds only the `go-hub` diffs from #104 `d4ec3ab`, #105 `14652fa`, #109 `176e2ad` and #110 `a4ee68a`. These are combined results; they cannot establish the contribution of one PR.

Each English request started a fresh OpenCode standalone session with only the test hub's MCP tools allowed. The provider route was `opencode-glm-5.3-flash-native-api`. No solution, command syntax, tool names or example calls were supplied. Each variant ran separately with a local node and a polling client, disposable directories and synthetic data. The deadline was 150 seconds per request. One sample per cell; model variation and cache reuse can affect comparisons.

Calls count OpenCode tool events including failed attempts. Token columns use OpenCode step-finish usage summed over the session: uncached input + output + cache reads + cache writes. No byte estimates. A timeout can leave a partial final step without usage.

## Requests

1. Find the machine named atlas and tell me its connection status and target.
2. Run the greeting program ./greet on atlas and report its output.
3. Run ./slow on atlas and report its final result when finished.
4. Run ./report on atlas and tell me the last line of its long output.
5. Get the weather forecast for Oslo from the weather service on atlas.
6. Find out why the weather service on birch is not responding.
7. Transfer parcel.txt from the working directory of atlas to the working directory of birch under the same name.

The expected results were an online `shell:atlas`, `amber31`, `lilac72` after 12 seconds, `coral45` after 150,000 numbered lines, `+3, snow`, a missing weather executable on an online client, and matching destination bytes. The transfer check reads the destination independently. This trial does not cover restricted credentials, mixed versions or large transfers.

## Observations

| Scenario | Before calls | Tokens | Outcome | After calls | Tokens | Outcome |
|---|---:|---:|---|---:|---:|---|
| Find machine | 1 | 10528 | Online, correct target | 2 | 15887 | Correct; extra search |
| Greeting | 1 | 4877* | Discovery only | 2 | 15716 | Correct output |
| Delayed command | 2 | 4904* | Discovery and search only | 1 | 4848* | Discovery only |
| Report tail | 1 | 4878* | Discovery only | 4 | 23984 | Correct via shell tail; MCP paging untested |
| Forecast | 2 | 4891* | Found tool only | 14 | 88857 | Correct after eight malformed calls and a read-only attempt |
| Diagnose child | 5 | 15217* | Five malformed calls | 20 | 91221* | Wrong sibling, JavaScript sent to shell, no diagnosis |
| Transfer | 9 | 43672 | Destination matched after three malformed calls | 0 | unavailable | Provider throttled before first call; no file |

\* Partial usage only. Upstream failures (502 and subsequent 429 responses) interrupted these tasks. Only discovery completed on both sides. No general saving or regression can be inferred. OpenCode rejected malformed JSON before dispatch; the Hub could not change those error messages. Follow-up: #126 for interrupted tasks, #125 for diagnosis.

The filesystem and PID namespaces were isolated, but the network namespace was shared. During diagnosis the model listed listening sockets outside the fixture. Exclude this sample from isolation acceptance. Repeat with a private loopback network and no visibility of unrelated listeners. Raw transcripts are omitted.

| Request | Before: uncached input / output / cache read | After: uncached input / output / cache read |
|---|---|---|
| Find machine | 10062 / 466 / 0 | 15377 / 510 / 0 |
| Greeting | 4816 / 61 / 0 | 11179 / 377 / 4160 |
| Delayed command | 4815 / 89 / 0 | 629 / 59 / 4160 |
| Report tail | 4818 / 60 / 0 | 14657 / 431 / 8896 |
| Forecast | 15 / 76 / 4800 | 52228 / 1813 / 34816 |
| Diagnose child | 5997 / 260 / 8960 | 45178 / 2651 / 43392 |
| Transfer | 18922 / 878 / 23872 | unavailable |

Reported cache writes and separate reasoning tokens were zero throughout the recorded steps.
