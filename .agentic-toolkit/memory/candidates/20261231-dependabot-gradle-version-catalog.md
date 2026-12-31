---
about: "Dependabot reads a Gradle version catalog only from an entry's own directory"
saw:
  - source/gt/internal/repogov/detect.go
---

As read from dependabot-core's Gradle file fetcher, `gradle/libs.versions.toml`
is fetched for the entry directory only, not for subprojects, included builds or
`buildSrc`. `collapseGradleBuilds` in `source/gt/internal/repogov/detect.go`
folds directories by their build files alone, so a folded directory with its own
catalog gets no updates for it.
