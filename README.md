# Process Parameter Trending App

Shows when a process parameter drifts, before a batch fails. Each parameter has a control chart with its specification, its normal range and a trend line that says in how many batches the limit is reached if the drift goes on.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run through its pages, forms, CSV import and API with test data, plus unit tests of the rules, trend line and capability figures. The control limits were compared with a published example of NIST. It has not been used in production and has not been connected to a real controller, historian or laboratory system.

## Features

- **Forecast in plain words:** "It rises by 4 kPa per 10 batches. If this goes on, it reaches the limit 110 kPa in about 9 batches."
- **Control chart** with specification, control limits, mean, trend line and recorded changes such as a new filter. Touch a point to open its batch.
- **Five rules** find a change while all values are still allowed. Each rule can be switched on or off for each parameter.
- **One signal, not fifty:** further points of the same kind join the open signal. People take it, add notes and close it with result, cause and action.
- **Advice for each parameter:** the text "Check first" appears with the drift.
- **Entry by batch**, also on a phone, plus CSV import and a JSON API.
- **Compare two parameters** batch by batch to look for what moves together.
- **Batch page** with every parameter of a batch, and what was not measured yet.
- **Report** with mean, spread, Cpk and Ppk for a period, to print or as CSV.
- **Late readings:** a parameter can expect a value every so many hours.

## How it works

1. Process engineering adds a parameter with its specification. A point on the chart is each reading or the mean of a batch.
2. Import old readings. "Old data" raises no signals.
3. Choose a time when the process ran well. The app calculates control limits from it and warns if those points were not stable themselves. Limits that are known already can be entered.
4. Enter or send new values. Broken rules and drifts raise signals.
5. Look into the signal, correct the process and close it. Record the change, so that everybody sees it on the chart.
6. After a real, wanted change set new control limits from that day on. Older points keep the old ones.

Wrong readings are excluded with a reason. They stay visible and can be restored.

## Rules and formulas

**Two kinds of limits.** The specification says what is allowed. The control limits say what this process normally does.

| Figure | Formula |
|---|---|
| Sigma | mean moving range ÷ 1.128 |
| Control limits | mean ± 3 × sigma |
| Trend line | straight line (least squares) through the latest points, 20 at most |
| Points left | (limit − trend line now) ÷ slope |
| Cpk | smaller distance from the mean to a specification limit ÷ (3 × sigma) |
| Ppk | the same with the standard deviation of all points |

| Signal | When | Kind |
|---|---|---|
| Outside the specification | a single reading, even if the batch mean is inside | alarm |
| Outside the control limits | a point beyond 3 sigma | alarm |
| Nine in a row | on one side of the center | warning |
| Six in a row | rising or falling | warning |
| Two of three | beyond 2 sigma on the same side | warning |
| Four of five | beyond 1 sigma on the same side | warning |
| Drift towards a limit | the slope is real with 99 % confidence and the limit is near | warning |

- The drift needs at least 8 points. "Near" means 10 points or fewer; the number is in the settings.
- Only process engineering closes an alarm. "Corrected" needs the action that was taken.
- After closing, the rules for several points start to count again.
- New control limits start a new count as well.
- Cpk and Ppk need 10 points. Comparing needs 8 batches.
- The same reading sent twice is skipped. Another value for the same parameter, batch and time is refused.
- An import or API call is saved completely or not at all.

The rules follow the common Western Electric and Nelson rules. Numbers of points differ between books, so compare them with your own procedure. Source for the formulas: [NIST/SEMATECH e-Handbook of Statistical Methods, section 6.3.2](https://www.itl.nist.gov/div898/handbook/pmc/section3/pmc32.htm).

**CSV import:** first line `parameter,lot,time,value`, up to 10 MB. Times are year first, such as `2026-12-22 14:05`. With semicolons or tabs a decimal comma is accepted.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8069 and enter the setup code printed in the terminal.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8069` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

**Backup:** the backup in the administration menu holds all records.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Overview | `/dashboard` | Viewer |
| Enter values | `/enter` | Production and laboratory |
| Parameters | `/parameters` | Viewer |
| Signals | `/signals` | Viewer |
| Batches | `/lots` | Viewer |
| Compare | `/compare` | Viewer |
| Readings | `/readings` | Viewer |
| Reports | `/reports` | Viewer |
| Import | `/import` | Process engineering |
| Settings | `/settings` | Process engineering |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | May |
|---|---|
| Viewer | read everything, export |
| Production and laboratory | also enter values, send them by API, record changes, take signals, add notes, close warnings |
| Process engineering | also CSV import, parameters, control limits, excluding readings, closing alarms, reopening signals, settings |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens. Sending values needs the role Production and laboratory.

    TOKEN=...
    BASE=http://127.0.0.1:8069/api/v1

    # send readings, 10,000 at most; "quiet": true is for old data
    curl -X POST $BASE/readings -H "Authorization: Bearer $TOKEN" -d '{"readings": [
      {"parameter": "PRES", "lot": "A29", "at": "2026-12-22T09:30:00Z", "value": 101.4}]}'

    # status and forecast of all parameters, of one, and its points
    curl -H "Authorization: Bearer $TOKEN" $BASE/parameters
    curl -H "Authorization: Bearer $TOKEN" $BASE/parameters/PRES
    curl -H "Authorization: Bearer $TOKEN" $BASE/parameters/PRES/points

    # signals that wait, and all values of a batch
    curl -H "Authorization: Bearer $TOKEN" "$BASE/signals?state=todo"
    curl -H "Authorization: Bearer $TOKEN" $BASE/lots/A29

The answer to new readings has `added`, `skipped` and the new `signals`: 201 if something was added, 200 if all were there already.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/readings` | Production and laboratory |
| GET | `/api/v1/parameters` | Viewer |
| GET | `/api/v1/parameters/{code}` | Viewer |
| GET | `/api/v1/parameters/{code}/points` | Viewer |
| GET | `/api/v1/signals` | Viewer |
| GET | `/api/v1/lots/{lot}` | Viewer |
<!-- /endpoints -->

## Limits

- **Not a safety function.** It does not stop a machine and does not replace an alarm of the controller.
- A forecast is a straight line, not a promise. A sudden fault gives no warning before.
- The rules assume independent values that are roughly normally distributed. Slow processes that are sampled very often give false signals.
- Every rule gives some false signals. The more rules are on, the more there are.
- No direct connection to controllers, OPC UA or historians. Another program must send the values by API or CSV.
- No e-mails or text messages. People have to open the app, or another program reads the signals by API.
- The batch page is no release of a batch. No compliance with any standard or law is claimed.
- One program and one data folder, no cluster.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
