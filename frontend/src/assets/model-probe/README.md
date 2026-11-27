# ModelTrace

Vendored from [xqy2006/ModelTrace at 09a0ae5](https://github.com/xqy2006/ModelTrace/tree/09a0ae5009d943aa6cb5dd3c914b83b7e70826ac). The original MIT license is included in this directory and published with the frontend at `licenses/ModelTrace.txt`.

| Local file | Source in ModelTrace | Adaptations |
| --- | --- | --- |
| `fingerprint-core.js` | `static/fingerprint-core.js` | Unchanged |
| `unified_bank.json` | `static/data/unified_bank.json` | Unchanged |
| `challenge-browser.js` | `static/challenge-browser.js` | Exposes the five selected template indexes for the server and uses a round-local ID. The prompt and random selection rules are unchanged. |

The scorer's raw probabilities include the unrepresented-model probability. A rejected decision has no accepted model, even when a library candidate ranks first.
