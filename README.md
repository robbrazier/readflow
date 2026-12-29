# readflow

Track your Kobo reads on Anilist and Hardcover using Calibre-Web and Calibre databases

## Pre-Requisites for this to actually be useful

Admittedly this is quite a niche tool. It's only really useful in the following scenario:

1. You own a Kobo eReader
2. You store all of your books in a [Calibre](https://calibre-ebook.com/) library
3. You run a [Calibre-Web](https://github.com/janeczku/calibre-web) or [Calibre-Web-Automated](https://github.com/crocodilestick/calibre-web-automated) server
4. You have configured your Kobo eReader to use the [Calibre-Web](https://github.com/janeczku/calibre-web/wiki/Kobo-Integration)/[Calibre-Web-Automated](https://calibre-web-automated.org/docs/devices/kobo/) Kobo Integration as the API endpoint

## Installation

1. Download the [GitHub Release binaries](https://github.com/RobBrazier/readflow/releases/latest)
compiled for MacOS, Linux and Windows (arm64, amd64 and i386)
2. Install with `go install`

    ```bash
    go install github.com/RobBrazier/readflow@latest
    ```

## Setup

Copy [config.example.toml](config.example.toml) to the config location
(eg. `~/.config/readflow/config.toml`), point `READFLOW_CONFIG` at a
file anywhere else, or configure everything via environment variables
(see [Environment Variables](#environment-variables)). If no config
file exists, readflow creates one from the current configuration -
defaults plus any environment variables - on startup. A `.env` file in
the working directory is also read (like systemd's `EnvironmentFile=`),
though real environment variables win over it.

## Sources

The source is where readflow gets your reading progress from. Only one
source can be enabled at a time, and it is set via `source.enabled` in
the config (or the `READFLOW_SOURCE`/`--source` option):

- `database` (default) - reads your reading progress directly from the Calibre
(`metadata.db`) and Calibre-Web (`app.db`) sqlite files, which need to be
accessible to readflow
- `cwa` - talks to the [Calibre-Web Automated](https://github.com/crocodilestick/Calibre-Web-Automated)
5.0+ [JSON API](https://calibre-web-automated.org/) instead, so no databases
need to be mounted:

    ```toml
    [source]
    enabled = "cwa"

    [source.cwa]
    url = "https://calibre-web.example.com"
    username = "your-cwa-username"
    password = "your-cwa-password"
    chapter_column = "chapters" # optional custom column *label* for chapter counts
    ```

    The equivalent environment variables are
    `READFLOW_SOURCE_CWA_URL`, `READFLOW_SOURCE_CWA_USERNAME`,
    `READFLOW_SOURCE_CWA_PASSWORD` and `READFLOW_SOURCE_CWA_CHAPTER_COLUMN`.

> [!NOTE]
> On the `cwa` source, `sync.days` can't be applied as a date filter (the API
> doesn't expose last-read timestamps), so readflow takes the ~25 most
> recently read books per day of window (capped at 200) and lets the targets
> skip anything that is already up-to-date.

## Sync

Once setup has been completed, you can run

```bash
readflow sync
```

And this will pull recent reads and sync them to the providers configured

Add `--dry-run` to preview what would be synced. It checks what each
target already knows about your books first, so it only shows the updates
that would actually happen - nothing is written to Anilist or Hardcover:

```bash
readflow sync --dry-run
```

> [!IMPORTANT]
> Currently you are required to set calibre identifiers for the providers in the
> books you want to sync. Any books missing these will be skipped.
>
> For Hardcover, `hardcover-id` (the book id) and `hardcover-edition` (the
> edition id) are preferred, with slug identifiers as a fallback - both the
> legacy `hardcover` and the `hardcover-slug` that
> [Calibre-Web-Automated](https://github.com/crocodilestick/Calibre-Web-Automated)
> writes:
>
> e.g. [hardcover-edition:31195795](https://hardcover.app/editions/31195795),
> [hardcover-id:2459845](https://hardcover.app/id/book/2459845),
> [hardcover:the-hobbit](https://hardcover.app/books/the-hobbit)
> or [anilist:53390](https://anilist.co/manga/53390)

> [!NOTE]
> Books missing from your Hardcover account are added automatically when
> progress is reported for them and the calibre book carries a
> `hardcover-edition` identifier - created from `hardcover-id`, or by
> looking the edition up on Hardcover. Books without one are skipped,
> since the created read would have no page counts to measure progress
> by. They inherit your Hardcover account privacy setting, so private
> accounts stay private - the same behaviour as
> [Calibre-Web-Automated](https://github.com/crocodilestick/Calibre-Web-Automated).
> Progress updates to books already on your account don't change their privacy.

> [!NOTE]
> When the `database` source is used, reading dates come from calibre-web
> as well: a new Hardcover read starts on the day you started the book,
> finishing uses the day the read status flipped, and new Anilist entries
> get `startedAt`/`completedAt`. The CWA API doesn't expose reading
> timestamps yet, so the `cwa` source falls back to the sync time.

![Calibre-Web Identifier Format](.github/readme/calibreweb-identifier.png)
![Calibre Identifier Format](.github/readme/calibre-identifier.png)

## Running on a Schedule

This is a `oneshot` CLI tool, so if you want to run it frequently, you'll need
to configure a cron job

On Linux systems this can be done with

```bash
crontab -e
```

As an example, the cron job I use is:

```crontab
0 * * * * /usr/local/bin/readflow sync 2>> /var/log/readflow.log
```

This runs every hour on the hour

## Running via Docker

```bash
docker pull ghcr.io/robbrazier/readflow
```

### Config File

Mount a config file at `/config/config.toml` and readflow picks it up
automatically:

```bash
docker run -v ./config.toml:/config/config.toml:ro ghcr.io/robbrazier/readflow
```

Any other path works via `READFLOW_CONFIG`, any other directory via
`READFLOW_CONFIG_DIR` (which looks for `config.toml` inside it), and
without either, the usual XDG location is used
(`~/.config/readflow/config.toml` inside the container).

### Environment Variables

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| Name                                    | Default           | Notes                                                                                                               |
|-----------------------------------------|-------------------|---------------------------------------------------------------------------------------------------------------------|
| READFLOW_CONFIG                         |                   | Path to the config file - beats the `/config` mount point and the XDG location                                      |
| READFLOW_CONFIG_DIR                     |                   | Directory to look inside for `config.toml` - used when `READFLOW_CONFIG` isn't set                                  |
| READFLOW_SOURCE                         | database          | `database` or `cwa` - see [Sources](#sources)                                                                       |
| READFLOW_TARGETS                        | anilist,hardcover | Defaults to all targets                                                                                             |
| READFLOW_SYNC_DAYS                      | 7                 | Number of days of reading history to sync                                                                           |
| READFLOW_SYNC_DRYRUN                    | false             | Log what would be synced without making any changes                                                                 |
| READFLOW_SYNC_QUIET                     | false             | Hide the per-book up-to-date lines; the summary and any changes still log                                           |
| READFLOW_TARGET_ANILIST_TOKEN           |                   | Anilist token - Retrieve from [here](https://anilist.co/api/v2/oauth/authorize?client_id=21288&response_type=token) |
| READFLOW_TARGET_HARDCOVER_TOKEN         |                   | Hardcover token - Retrieve from [here](https://hardcover.app/account/api/keys/new?scope=read%3Acatalog+read%3Alibrary+read%3Ame%3Acontent+write%3Alibrary)                                           |
| READFLOW_SOURCE_DATABASE_CALIBRE        | /data/metadata.db | `database` source - mount your metadata.db here                                                                     |
| READFLOW_SOURCE_DATABASE_CALIBREWEB     | /data/app.db      | `database` source - mount your app.db here                                                                          |
| READFLOW_SOURCE_DATABASE_CHAPTER_COLUMN |                   | `database` source - calibre column *key* holding chapter counts, eg. `custom_column_1`                              |
| READFLOW_SOURCE_CWA_URL                 |                   | `cwa` source - Calibre-Web Automated 5.0+ server url                                                                |
| READFLOW_SOURCE_CWA_USERNAME            |                   | `cwa` source - CWA account username                                                                                 |
| READFLOW_SOURCE_CWA_PASSWORD            |                   | `cwa` source - CWA account password                                                                                 |
| READFLOW_SOURCE_CWA_CHAPTER_COLUMN      |                   | `cwa` source - optional custom column *label* for chapter counts                                                    |
| CRON_SCHEDULE                           | @hourly           | Docker only - see [crontab.guru](https://crontab.guru/#@hourly) for syntax                                          |
<!-- markdownlint-restore -->

### Deprecated Environment Variables

The unprefixed variables below are **deprecated** and will be removed in a
future release. They still work, but every run logs a warning - switch to the
`READFLOW_` prefixed equivalents listed above.

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| Name                | Default           | Replacement                               |
|---------------------|-------------------|-------------------------------------------|
| SOURCE              | database          | `READFLOW_SOURCE`                         |
| TARGETS             | anilist,hardcover | `READFLOW_TARGETS`                        |
| SYNC_DAYS           | 1                 | `READFLOW_SYNC_DAYS`                      |
| DRY_RUN             | false             | `READFLOW_SYNC_DRYRUN`                    |
| COLUMN_CHAPTER      | false             | no replacement - superseded by per-source `chapter_column` settings; the value `false` disables chapter counts |
| DATABASE_CALIBRE    | /data/metadata.db | `READFLOW_SOURCE_DATABASE_CALIBRE`        |
| DATABASE_CALIBREWEB | /data/app.db      | `READFLOW_SOURCE_DATABASE_CALIBREWEB`     |
| TOKEN_ANILIST       |                   | `READFLOW_TARGET_ANILIST_TOKEN`           |
| TOKEN_HARDCOVER     |                   | `READFLOW_TARGET_HARDCOVER_TOKEN`         |
<!-- markdownlint-restore -->

### Run modes

#### Cron Job

```bash
docker run -e CRON_SCHEDULE="@daily" ghcr.io/robbrazier/readflow
```

#### One-off Sync

```bash
docker run ghcr.io/robbrazier/readflow sync
```
