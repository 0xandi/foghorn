# Contributing

**Outside contributions are not accepted yet.** Pull requests from others are closed without being merged for now. Bug reports and ideas are welcome as [issues](https://github.com/0xandi/foghorn/issues); please describe the problem instead of attaching a patch.

The rest of this file says how it will work once contributions open.

## The contributor agreement

Every contributor agrees to the [Contributor Licence Agreement](CLA.md), by ticking the box in the pull request. In short:

- You keep the copyright in your work.
- You give the owner of Foghorn, 0xandi, a broad licence to it, including the right to use it in closed commercial products and to license it to others under other terms.

**Why:** Foghorn is published under the AGPL, and the owner also builds and sells closed products on the same engine and offers commercial licences. The AGPL alone would not allow that with code that belongs to someone else. If you do not want your work used that way, please do not contribute it. You can still use, change and share Foghorn under the AGPL.

## Before you open a pull request

- Open an issue first and agree on the change there.
- Submit only your own work. Name every part that comes from elsewhere, with its licence.
- Run what CI runs: `gofmt -l .` (prints nothing), `go vet ./...` and `go test ./...`.
- After a change of the dependencies, run `go run ./tools/notices` and commit `THIRD_PARTY_NOTICES.md`. It fails when a new module has no licence, or one that does not fit both the AGPL and a closed product.
