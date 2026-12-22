# Pictures and recordings outside the database

Two kinds of values lie inline in the hub's database and are most of its size on a busy installation: the pictures
people attach to their messages (`history_entries.body`, a data URL) and the audio of the dictation recordings
(`voice_takes.audio`, base64). With `HUB_DB_BLOBS=s3` the hub keeps them in its bucket and the row only names them.

| `HUB_DB_BLOBS` | What it does |
| --- | --- |
| `db` (default) | everything stays in the database, as before |
| `s3` | new pictures of 32 KB and more and new recordings go to the bucket, and the ones the rows hold now are moved there in the background |

`s3` needs a bucket the hub already has: `HUB_STORAGE=s3` with `HUB_S3_*` (objects under `<prefix>db-blobs/`), else
`HUB_STORE_S3_*` (`<prefix>/db-blobs/`). A hub with neither works as before and keeps everything in the database.

What people see does not change: the hub puts the picture back into the page it answers, and a recording plays from the
same address.

## Turning it on

1. Upgrade every replica first, with the setting left out. A hub of this version reads both forms whatever the setting
   says; an earlier one shows a moved picture as a broken image and a moved recording as one without audio.
2. Take a backup of the database, and make sure the bucket is in your backups from now on: the database alone is no
   longer the whole history.
3. Set `HUB_DB_BLOBS=s3` and roll the replicas. Replicas with different settings may run side by side meanwhile.

The first pass over the old rows starts about five minutes after the start, on one replica: it reads the entries in
the order of their key, moves one value every 200 ms, and is repeated once a day. An object is read back and compared
before the value leaves its row, and the row is changed only if it still holds what was read. While the bucket does not
answer, new values stay in the database and the pass goes on later. The log says how many were moved.

Postgres does not give the freed space back to the disk by itself: the space inside the table is used again by new
rows. To shrink the files run `VACUUM FULL history_entries` and `VACUUM FULL voice_takes` in a maintenance window (it
locks the table and needs room for a copy of it), or use `pg_repack`.

**Going back.** `HUB_DB_BLOBS=db` stops moving; what is in the bucket stays there and is read from there, so the bucket
must stay configured, under the same prefix. A version of the hub without this feature cannot read the moved values.

## When an object goes

Every object belongs to one chat or one recording and is named by a row of `db_blobs`; it is never shared, and an id
written into another chat's message opens nothing. When the hub's copy of the chat is removed
([history.md](history.md#a-chat-deleted-on-its-machine)), or the recording is removed, recorded over or past its term
([voice-takes.md](voice-takes.md#keeping)), or the space is deleted, an hourly pass marks the object and removes it a
day later. Nothing is removed by age.
