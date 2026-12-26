# Provenance of bundled inputs

Run `go test -count=1 ./tools` in the source tree. The tests compare five
files against reviewed SHA-256 values after normalizing Windows line endings.
They also round-trip the compiled artifact descriptor. The test needs the
project's Go dependencies and works in a shallow checkout.

Four inputs and the base workflow schema match the corresponding Git blobs in
[nektos/act at 9ae6f10](https://github.com/nektos/act/tree/9ae6f10002ba61c3af7112d2a2df1458e22d872a/pkg).
The layout change in `48b5e33` moved `pkg/` to `internal/`. To verify a
particular input in a clone containing the upstream history, compare
`git rev-parse 9ae6f10:pkg/runner/hashfiles/index.js` with
`git rev-parse HEAD:internal/runner/hashfiles/index.js`, substituting the
paths below. For the workflow schema compare the parent of `8ecf6b1` with
upstream, then review the local extension below. The test digests cover
the shipped inputs, including local changes.

## Artifact messages

[act #2224](https://github.com/nektos/act/commit/e1e5671e3d9ed4672fb58e90e0d9d064a0e45d9d)
removed the proto source. Gitea v1.22.0 provides both
[artifact.proto](https://github.com/go-gitea/gitea/blob/v1.22.0/routers/api/actions/artifact.proto)
and [generated Go](https://github.com/go-gitea/gitea/blob/v1.22.0/routers/api/actions/artifact.pb.go).
Changing only `package actions` to `package artifacts` in that output
reproduces `internal/artifacts/artifact.pb.go` byte for byte. Its header
records protoc v4.25.2 and protoc-gen-go v1.32.0.

To verify the wire schema independently, compile from the directory holding
`artifact.proto` with the well-known timestamp and wrapper imports available.
Use `protoc -I . -I "$PROTOBUF_INCLUDE" --descriptor_set_out=artifact.pb artifact.proto`
in a scratch directory. Decode the output as a `FileDescriptorSet` and
serialize its first `FileDescriptorProto` deterministically before hashing.

| Input | SHA-256 |
| --- | --- |
| Gitea source | `e88c9c71eb44c9e47ed7b54cdd58a667a309bdf59be17885f9dac8a36b18086d` |
| Single file descriptor | `4338a156ca92e5c3dc333a2239a8a322f548175f0d65154036964f6cf8cc104f` |

On 2026-12-26 libprotoc 29.0 reproduced the embedded 1,917-byte descriptor.
The original Go plugin command and package mapping remain unverified.

## Embedded JavaScript

- `internal/runner/hashfiles/index.js` came through [act #1940](https://github.com/nektos/act/pull/1940).
  Start with [actions/runner v2.308.0 output](https://github.com/actions/runner/blob/v2.308.0/src/Misc/layoutbin/hashFiles/index.js)
  (SHA-256 `98967155dbdb501ebc92f1b2ef8bc72d1db3c324f33f8075df968b7501fc8705`).
  Trim trailing whitespace per line, terminate with one LF and apply
  [act's two comment corrections](https://github.com/nektos/act/commit/ac13a1b20df895f2334a052a3b431a12af6e0afc).
  This reproduces the embedded bytes. Multiple runner tags share that bundle.
- The [source directory](https://github.com/actions/runner/tree/v2.308.0/src/Misc/expressionFunc/hashFiles)
  contains `src/hashFiles.ts`, `tsconfig.json`, `package.json` and
  `package-lock.json`. The build uses TypeScript 5.1.6 and ncc 0.36.1
  via `npm run build` and `npm run pack`. The historical Node/npm environment
  and a fresh TypeScript rebuild have not been verified. The notices cover
  the [runtime lockfile](https://github.com/actions/runner/blob/v2.308.0/src/Misc/expressionFunc/hashFiles/package-lock.json)
  conservatively, including packages a bundler may omit.
- `internal/runner/res/trampoline.js` is the checked-in shell launcher from
  [act #293](https://github.com/nektos/act/commit/5752a03dcd20a4ef922f6087da4b22b480d1f593).
  Use the pinned act blob above for the subsequent lint edits.

## Embedded schemas and configuration

[act #2416](https://github.com/nektos/act/pull/2416) identifies the schema
sources. Comparisons use parsed JSON, ignoring formatting and any BOM.

- `internal/schema/action_schema.json` equals [runner v2.319.1 action_yaml.json](https://github.com/actions/runner/blob/v2.319.1/src/Runner.Worker/action_yaml.json).
- `internal/schema/workflow_schema.json` at introduction equals
  [languageservices release-v0.3.10 workflow-v1.0.json](https://github.com/actions/languageservices/blob/release-v0.3.10/workflow-parser/src/workflow-v1.0.json).
  Apply [models permission](https://github.com/nektos/act/commit/bd4bc99ec4ddf633e73e69baf0d7f7b9bbef880b)
  and [description on both workflow roots](https://github.com/nektos/act/commit/515dd6612cc3f6147f8d8ec3ebb4f9e016f4cfa8)
  to reproduce the upstream object. Local commit `8ecf6b1` adds the
  `queue` string property to `concurrency-mapping`. Removing that line
  reproduces the original upstream file.

`internal/cli/version.go` embeds `internal/cli/VERSION` as a fallback after
the linker value and Go build metadata. Repository CI and lint settings
are build inputs. Their presence does not bundle the tools or container
images in the CLI. See NOTICE for copied code and the source tree's license
files. Check linked Go modules and distributed images separately for each
release. The original choice of tags is unknown where releases share identical content.
