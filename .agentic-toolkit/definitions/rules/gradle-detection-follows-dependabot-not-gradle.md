---
description: gt repo init's Gradle detection follows what dependabot-core fetches, not what Gradle evaluates.
---

# Model Gradle detection on dependabot-core's fetcher, not on Gradle

A Dependabot entry updates only the build files Dependabot fetches from its
directory. Dropping a directory on Gradle's reading of a build, where
Dependabot reads it differently, leaves that directory with no updates.

## Applies to

`source/gt/internal/repogov/detect.go`: `collapseGradleBuilds`, `gradleFetch`
and `parseGradleSettings`.

## Example

A settings-file form that Gradle accepts and dependabot-core's parser misses is
not a reason to widen the pattern here. Change it to follow a change in
dependabot-core's Gradle `FileFetcher` or `SettingsFileParser`.
