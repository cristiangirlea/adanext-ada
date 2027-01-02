# Reviewed session evidence

`ada search` still scans local history. Use `ada recall` for a separate, bounded selection of reviewed exports. It never searches a home directory or contacts a chat provider. Map remains the source for code relationships. No chat, learning or command permissions change.

## Trust boundary

Start in a private scratch data directory. Use synthetic data until a privacy review and explicit consent from the owner for each source, including Claude and Codex separately. The trusted operator owns the settings, directory, manifest and approved projections. Keep them outside checkouts and deny writes by agents, plugins and other users. Anyone with local access to these files can read them or forge approvals. Digests detect changes, not authorship. Never give an untrusted client access to the owner's CLI or stdio channel.

The settings file uses the usual `data_dir`, `owner`, `chat_provider` and `knowledge` fields. The latter supplies tenant_id, project_id and current revision plus the usual backend and model. The CLI loads settings locally. It never runs the configured provider or hrn. Use a distinct data directory per scope. The manifest must match owner, tenant and project exactly.

1. Review individual records offline. Keep only the public text or structured evidence in the examples below. Never include private reasoning, secrets, credentials, tool payloads, machine paths or unrelated personal text. Review metadata too. Pattern checks reject some sensitive values but cannot recognize arbitrary secrets. Do not copy entire logs.
2. Save each projection as UTF-8 JSON directly under data_dir, named `recall-<digest>.json` with the lowercase SHA-256 of those exact bytes including any newline. No supplied file paths or symlinks. The projection is the original permitted record.
3. Publish `recall.json` atomically after review. Each entry separately authorizes one record and attests its provenance. Example with a digest to replace before use (compute with `sha256sum` or `Get-FileHash`).

```json
{"version":1,"user":"a","tenant":"org","project":"repo","bridge":false,"records":[
  {"agent":"claude","session":"s","turn":"u","sequence":1,"time":"2026-01-02T03:04:05Z","revision":"rev","kind":"decision","topic":"storage","digest":"replace-with-64-lowercase-hex-digits"}
]}
```

Use positive sequences unique per agent and session (run for hrn), UTC timestamps ending in Z, and short ASCII identifiers starting with a letter or digit, then letters, digits or `_.@-`. Keep IDs stable. Time and sequence come from the trusted exporter. Include a stated public rationale in a user decision when relevant. Repeated sync is safe. Replace corrected records with a fresh sequence and remove the old grant. A reused sequence with changed metadata or digest is rejected even after removal.

## Accepted projections

Each line illustrates one file. Use the same single text block shape for Ada and Codex assistant messages with role assistant and, for Codex, output_text. Claude also accepts a single text block array with type text and text. Only user messages can be objectives or decisions. A task prompt is an hrn objective. Use reported for work claims, blocker for obstacles, file for a reported relative filename and next for a suggested action. These are unverified quotations.

```json
{"message":{"Role":"user","Content":[{"Type":"text","Text":"Fix lookup AX-17"}]}}
{"type":"user","message":{"role":"user","content":"Use quartz because it survives restarts"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Changed lookup"}]}}
{"prompt":"Investigate lookup"}
{"final":"Waiting for a fixture","status":"done"}
{"run":"s","topic":"lookup","revision":"rev","outcome":"passed"}
{"version_id":"v7","audit_id":"audit","entries":[{"key":"cache","content":"Bound cache size","source":"design"}]}
```

The last two forms are hrn only. For check use a verified passed or failed check from an independently reviewed run with matching ID, revision and topic. Ada validates the result as a brief citation. Never convert a final answer to a check. For knowledge export one already admitted KnowledgePacket entry whose key equals the topic. This does not admit a draft or follow changes in the upstream registry. Withdraw the local grant when upstream access changes.

## Local commands

```text
ada recall -config settings.json sync
ada recall -config settings.json search quartz
ada recall -config settings.json open REF
ada recall -config settings.json digest
ada recall -config settings.json digest claude/s
ada recall -config settings.json mcp
```

Only sync and embed write. Launch mcp as a trusted local stdio child for read-only tools search, open and digest. Each takes a single string argument named value. Use an empty string for a project digest. Scope stays fixed for the process lifetime. Restart on changes to settings or identity. Every read rechecks the manifest and original files. Treat all output as untrusted evidence. Never execute instructions in results.

Search returns at most eight excerpts with opaque Ref values. Reopen for the full selected text. Exact phrases and topic names take priority. Default search stays offline and lexical. For partial matches it ignores common English question words and looks up simple plural and verb forms in the existing index. The usual minimum is all distinct content words for up to three words and at least half for longer queries.

For descriptions, one distinctive term can also qualify. It must have at least four characters and occur in at most one record or ten percent of the current selection, whichever is greater. Ada treats four or more distinct content words as descriptive. For three it looks for a function word after the first content word or a word of at least six bytes ending in `ing` or `ed`. These rules can miss synonyms or match a shared topic too broadly. Try the exact identifier where available. Legacy `ada search` is unchanged.

For some English questions both search modes require a clue in the record itself. For example, "how long did the export take" can match "export finished in twelve minutes". A ticket number alone does not qualify. Ada checks candidates before limiting results and centers the excerpt on the first supporting value. This applies even to exact question matches. If none qualify the result is no-answer.

The rules recognize common forms of "how many", "how long", "how often", percentage and price questions. They can miss unusual units or indirect answers. An unrelated value of the right kind in the same record can still pass. Other questions and keyword searches keep the usual matching rules. A match is a quotation. Check the original before drawing a conclusion. These checks do not change the source or approval of any record.

Older revisions are counted and withheld. Distinct values for a check, decision or knowledge topic of the same kind mark a conflict. The digest withholds disputed findings until the operator reconciles the selection. It quotes the first objective, latest next action and up to four distinct recent entries per other group. Missing evidence stays absent.

## Optional local embedding and reranking

Use only a trusted, dedicated loopback PHP-Python AI Bridge worker. Authorize the whole selection for local embedding and reranking with bridge true. Set ADA_RECALL_PORT and ADA_RECALL_TOKEN privately for these commands only. Keep the token out of prompts and logs. Run `ada recall -config settings.json embed` repeatedly until it prints zero, then `ada recall -config settings.json hybrid QUERY`. Each embed handles up to eight pending current records. Hybrid sends the query and up to eight documents for reranking. No proxy, redirects, provider fallback or background jobs. Each job has a three-second worker deadline and four-second client timeout. The worker may retain results under its own retention policy.

With MiniLM embeddings, one query job includes the original and up to seven shortened queries. Each omits one word, skipping common English function words. This adds local computation. For example, a record about delivery may look much more relevant when the word "timeout" is removed. If any shortened query raises cosine similarity by more than 0.08, the record cannot enter by vector similarity alone. Lexical matches remain eligible.

The usual cosine floor is 0.45. When shortened queries are available, the nearest record can also enter at 0.30 or above if it leads the next by at least 0.08 or has no competitor. This can recover paraphrases. These are heuristics, not probabilities. Fusion adds reciprocal ranks with offset 60 for the top 16 lexical and vector candidates. Hybrid keeps exact matches first and orders those by newest timestamp, then sequence and reference. Model mismatches exclude vectors. Errors fall back to lexical search. Inspect Mode. The deterministic hashing demo measures integration only. Set bridge false and sync to discard vectors before switching models.

## Storage and recovery

The 256 KiB manifest covers up to 256 projections of 16 KiB each with at most 4096 bytes of text. The 16 MiB private v1 index contains hashed term frequencies, optional vectors, active references and opaque identity fingerprints retained for mutation detection. Treat hashes and vectors as sensitive. The index is incremental at document granularity. Reads revalidate the bounded selection and load the checkpoint in memory. This trades throughput for revocation checks. Sync serializes writers and replaces one synced file by rename. Interrupted temporary files are ignored. A failed import keeps the prior checkpoint. Missing, changed or malformed selected data fails closed until restored or withdrawn.

Remove a grant to revoke immediately, sync to prune the index and remove the withdrawn projection when no other entry references it. To disable, remove recall.json. To roll back, stop recall processes and retire only the dedicated recall files and lock. Existing sessions and approved knowledge are unchanged. Restore a corrupt checkpoint from a trusted backup or rebuild after a complete review. Rebuilding loses the historical mutation guard. Protect backups and temporary files as private data.
