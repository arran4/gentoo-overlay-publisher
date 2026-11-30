# Configuration API

Use `config.Parse` for the optional publisher file. Use `config.ParseGoReleaserStanza` to read the same `gentoo_overlays` from GoReleaser YAML. The GoReleaser adapter discovers this file at the verified release commit. Selecting `none` skips discovery. Select an explicit path when both default filenames exist at the release commit.

A caller that already has typed preferences can resolve them in memory.

```go
import "github.com/arran4/gentoo-overlay-publisher/config"

explicit, err := config.FromTyped("explicit inputs", config.GentooOverlay{
    Name: "header",
    Category: "app-text",
    License: "MIT",
    PublishPolicy: config.PublishPolicy{
        Repository: config.Repository{Owner: "arran4", Name: "gentoo-overlay-publisher-smoke-overlay"},
    },
})
if err != nil {
    return err
}
packages, err := config.Resolve(config.Context{ProjectName: "header"}, explicit)
if err != nil {
    return err
}
// packages[0].PackageDir() == "app-text/header-bin"
```

Pass layers in increasing priority, starting with verified existing package conventions, followed by GoReleaser, publisher YAML and explicit overrides. The resolver merges entries with the same ID or matching package and repository destination. Different values may be supplied through a higher-priority layer with the same ID. An explicit `id: default` can target a single entry that omitted its ID, including when the override supplies a different repository or package. Duplicate IDs, duplicate destinations, and ambiguous overrides are errors. The result has field-level provenance keyed by YAML path.

- A new package can derive its name from the verified project name, its category from the `app-misc` default, and its ordinary install directory from the `/usr/bin` default. Supply a Gentoo license explicitly.
- A GoReleaser entry with an explicit `bindir: /opt/bin` keeps that directory when a publisher layer changes only `description` or a PR setting. Each install family is replaced as one list.
- To remove an inherited `doman` list, set `doman: []` to specify an empty list, or `doman: null` to clear the preference. An omitted list is inherited. Typed callers can supply an empty slice through `config.FromTyped`. Go zero values in a typed entry mean omitted, so use `config.FromTypedEntries` when a typed layer must override an inherited value with `false`, `0`, an empty string or an empty list, or clear it like YAML `null`.

  ```go
  override, err := config.FromTypedEntries("explicit inputs", config.TypedEntry{
      Overlay: config.GentooOverlay{Name: "header"},
      Set:     []string{"meta_cache", "keep_versions"},
      Clear:   []string{"homepage", "doman"},
  })
  ```

  `Set` and `Clear` take YAML paths such as `meta_cache` or `repository.pull_request.base.branch`. `Set` supplies the typed value even when it is zero or empty. `Clear` removes an inherited value and applies the field's default if any. Unknown paths, credential paths and paths in both lists are errors. `config.FromTyped` is unchanged and still omits zero values. Pointer fields such as `bin` and `thin_manifests` already distinguish an explicit `false`.
- If one override matches an ID on one entry and a destination on another, add an unambiguous ID-only override. When the release checkout does not corroborate the desired archive or tag, correct the artifact evidence before publication. Policy cannot change the verified release facts.

Repository settings are portable preferences, defaulting to a Draft PR. Unsupported legacy publication behavior needs an explicit runtime decision at the publication boundary. Supply authentication there. Inline tokens and private keys are rejected. The resolver substitutes only literal release placeholders. GoReleaser hooks, shell commands and arbitrary templates remain outside configuration resolution.
