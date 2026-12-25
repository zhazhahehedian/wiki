# Third-Party Notices

## Agent access

The backend uses the following modules for MCP transport and input validation. The linked files reproduce the licenses from the modules pinned in [go.mod](backend/go.mod).

| Module | Version | License |
|---|---|---|
| [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk/tree/v1.9.1) | v1.9.1 | [Apache-2.0 and remaining MIT contributions, per upstream transition notice](backend/third_party/mcp/LICENSE.go-sdk) |
| [google/jsonschema-go](https://github.com/google/jsonschema-go) | v0.4.3 | [MIT](backend/third_party/mcp/LICENSE.jsonschema-go) |
| [segmentio/encoding](https://github.com/segmentio/encoding) | v0.5.4 | [MIT](backend/third_party/mcp/LICENSE.encoding) |
| [segmentio/asm](https://github.com/segmentio/asm) | v1.2.1 | [MIT No Attribution](backend/third_party/mcp/LICENSE.asm) |
| [yosida95/uritemplate](https://github.com/yosida95/uritemplate) | v3.0.2 | [BSD-3-Clause](backend/third_party/mcp/LICENSE.uritemplate) |
| [golang.org/x/oauth2](https://pkg.go.dev/golang.org/x/oauth2) and [golang.org/x/time](https://pkg.go.dev/golang.org/x/time) | v0.35.0 and v0.15.0 | [BSD-3-Clause](backend/third_party/mcp/LICENSE.go-x) |

## LiveAgent

- Project: LiveAgent
- Source: https://github.com/Stack-Cairn/LiveAgent
- Source commit: `d5a27420633390aa53b72c0fade011f69ad8be4b`
- License: MIT License
- Copyright: Copyright (c) 2026 Stack-Cairn

Migrated source mapping:

- `crates/agent-ui/src/components/chat/TaskProgressIndicator.tsx` -> `frontend/components/liveagent/task-progress-indicator.tsx` (adapted to the existing tool-call model and lucide icon set)
- `crates/agent-ui/src/components/chat/TaskProgressIndicator.tsx` -> `frontend/styles/liveagent.css` (extracted and renamed only the progress indicator tokens and surface styles used by this product)

No LiveAgent Gateway, Tauri, Git, terminal, desktop runtime, or protocol code is included.

MIT License

Copyright (c) 2026 Stack-Cairn

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## Nuwa Skill methodology adaptation

The Skill builder's expert perspective template adapts the requirements diagnosis and thinking-framework extraction approach from [alchaincyf/nuwa-skill](https://github.com/alchaincyf/nuwa-skill), Copyright (c) 2026 Huashu (花叔), MIT licensed. The upstream Skill is not executed by the platform. Pinned revision and adaptation notes: [ATTRIBUTION.md](backend/internal/skillbuilder/prompts/ATTRIBUTION.md). Full license: [NUWA_LICENSE](backend/internal/skillbuilder/prompts/NUWA_LICENSE).
