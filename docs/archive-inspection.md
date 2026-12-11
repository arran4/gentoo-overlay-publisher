# Public archive inspection

Use `release/archive.Inspect(reader, options)` to inspect bounded downloaded bytes, or `InspectBytes(data, options)` if already buffered. Supply trusted expected size and SHA256 digest (or checksum algorithm and checksum), the archive format, Linux architecture and optional wrapper and explicit binary paths. It returns a `release.Archive` with verified hashes, members and executable paths, suitable for `ebuild/render.Generate`. It never executes members or accesses the network. GoReleaser release discovery retains its own adapter and uses the same inspector.

The current inspector rejects unsafe paths, non-regular members and ambiguous executable selection. It supports tar, tar.gz, tar.xz and ZIP. Explicit paths are relative to the declared wrapper; automatic selection requires exactly one matching ELF executable. It does not infer an undeclared wrapper or verify an ARM ABI from the header alone.

## Example

Given a caller-verified release identity and trusted archive metadata:

```go
verified, err := archive.Inspect(reader, archive.Options{
    ID: "cli", Name: assetName, URL: assetURL,
    Architecture: "amd64", Format: "tar.gz",
    Size: publishedSize, Digest: publishedSHA256,
    BinaryPaths: []string{"app"},
})
if err != nil {
    return err
}
candidate, err := render.Generate(policy, release.Release{
    Identity: identity,
    Archives: []release.Archive{verified},
}, gentooVersion, nil)
```

Here `policy` is the resolved public configuration and `publishedSHA256` is the trusted digest string prefixed with `sha256:`. The caller owns obtaining release facts and checking errors; the inspector neither downloads an archive nor authenticates its origin.
