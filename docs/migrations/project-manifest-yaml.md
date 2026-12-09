# Project manifests use YAML

Convert `.xwing-env.json` to `.xwing-env.yaml`, then remove the JSON file in the
same change. Xwing refuses the old filename even when a YAML manifest exists.
Keys, values and installer argument order stay the same.

Before:

```json
{
  "project": "example",
  "profiles": ["local"],
  "tools": {
    "example": {"install": ["make", "install"]}
  }
}
```

After:

```yaml
project: example
profiles: [local]
tools:
  example:
    install: [make, install]
```

The YAML manifest must be a regular file of at most 1 MiB. YAML accepts
comments. Xwing rejects unknown fields, duplicate keys, multiple
documents and non-mapping roots. Quote environment defaults that should remain
strings, such as `default: "3000"`. `xwing config env init` creates missing files
and preserves the bytes of an existing manifest, including comments.

Run `xwing config env inspect --path <repository>` to validate the converted
manifest. CLI JSON output and internal state formats are unchanged. Central
profile values and `.env-load` keep their existing locations and behavior.
