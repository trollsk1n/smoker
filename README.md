# smoker

[Русская версия](README.ru.md)

smoker checks a live API the way an application uses it. It sends the requests of a real client in their real order, carries tokens and IDs from one answer to the next request, and compares every answer with your expectations and with your OpenAPI document.

A project is a folder of YAML files. Connecting an API takes no code.

```yaml
name: Purchase
profile: ios
cases:
  by_phone:
    title: Signed in, opened the cart, paid
    given: [ signed_in ]
    steps:
      - parallel:
          - GET /home: 200
          - GET /cart: 200
            expect: { data.total: { type: number, min: 0 } }
            save: { cart: data.id }
      - POST /cart/$cart/pay: [ 200, 202 ]
        body: { method: 1 }
```

## Why

Tests that call endpoints one by one miss the failures that live between requests: a token that is not refreshed, a screen that sends four requests at once, a second phone that signs the first one out, a value that a background job saves too late. smoker describes the path of a person instead of a list of endpoints.

- **Real clients.** A profile describes who sends the requests: headers, device data, authorization rules. One project can have an iPhone, an Android phone and a TV, each with its own API and document.
- **Several devices in one case.** One phone starts a marathon and another joins it; a TV shows a QR code and a phone confirms it.
- **Preparation and cleanup.** `given` creates the state a case needs, `cleanup` removes it even after a failure or Ctrl+C.
- **OpenAPI 3.0 and 3.1.** Every answer is compared with its schema. Documents split into files are supported.
- **Mistakes are found before the run.** `smoker check` finds unknown keys, variables, groups, secrets and undocumented requests without sending anything.
- **Respect for the server.** smoker waits for the limits of the server instead of running into them, and never repeats `POST` and `PATCH`.
- **No secrets in reports.** Values from the secrets file, tokens and other fields with secret names are replaced with `***`.

## What it is not

- Not a load test: cases run one after another, because they share test accounts.
- Not a UI test: it sends what the application sends, but does not open the application.
- Not a monitoring system: `smoker watch` repeats the run and writes to Telegram, but there are no graphs and no history. For cron and CI there are the exit code, HTML, JSON and JUnit.
- WebSocket, gRPC and cookies between requests are not supported. Only JSON answers are parsed, any other body is a string.

## Quick start

You need Go 1.27.

```bash
go install github.com/trollsk1n/smoker/cmd/smoker@latest
```

Or build it from the source:

```bash
go build -o bin/smoker ./cmd/smoker
```

```bash
bin/smoker run -p example -e public
```

The example opens a public repository through the GitHub API and needs no account.

## Commands

| Command | What it does |
| --- | --- |
| `smoker check -p <folder> -e <environment>` | Looks for mistakes in the files. Sends nothing. |
| `smoker list -p <folder> -e <environment>` | Shows the cases. |
| `smoker run -p <folder> -e <environment>` | Runs them. |
| `smoker watch -p <folder> -e <environment>` | Runs them on a schedule and tells Telegram what changed. |

Options of `run`:

| Option | Meaning |
| --- | --- |
| `--only android/03` | Only the cases whose ID contains this text. May be repeated, `*` replaces any text. |
| `-v` | Show every request and warning. |
| `--html file` | A page for people: what broke and why, the request and the answer, all the cases by application. One file that also opens on a phone. |
| `--json file`, `--junit file` | A report for programs. GitLab reads JUnit itself, GitHub needs an action for it. |
| `--lang ru` | Language of the reports and messages instead of `language` from `smoker.yaml`. |
| `--real-pace` | Keep the pauses of a person. |
| `--on-request` | Also run the cases marked `run: on_request`, for example paid ones. |
| `--allow-protected` | Allow an environment with `protected: true`. |

Exit code: `0` – all is well, `1` – a case failed, `2` – smoker could not run: a mistake in the files or an unknown environment.

### Results of a case

| Status | Meaning |
| --- | --- |
| `passed` | Every step answered as expected. |
| `failed` | A step or the cleanup went wrong. The report has the request, the answer, the place in the file and the request ID of the server. |
| `blocked` | The preparation failed, so the case itself was not checked. Exit code `1`. |
| `skipped` | `run: manual`, or `run: on_request` without the option. |

A case stops at the first failed step. The exception is a `GET` without `save`: one broken block of a screen does not hide the other mistakes.

Warnings do not fail a case: a slow answer, a repeated request, a difference from the document (unless `openapi.strict` is on).

## On a schedule

```bash
smoker watch -p my-project -e dev --every 3h --state state/watch.json
```

The first run starts at once, the next one 3 hours after the start of the previous one. `watch` also takes the options of `run`. It reads the files again before every run and works until it is stopped.

| Option | Meaning |
| --- | --- |
| `--every 3h` | Time from start to start, 3 hours by default. |
| `--before "command"` | Shell command before each run, for example to update the documentation. If it fails, the scenarios are not run. |
| `--after "command"` | Shell command after each run, even after a failed one. For test data the API cannot delete. |
| `--state file` | Remembers what is broken, so a restart does not repeat the message. |

Messages go to Telegram when these variables are set:

| Variable | Value |
| --- | --- |
| `SMOKER_TELEGRAM_TOKEN` | Token of the bot. |
| `SMOKER_TELEGRAM_CHAT` | ID of the chat. |
| `SMOKER_TELEGRAM_THREAD` | Topic of a group, may be absent. |

A message is sent only when something changed: a case broke or works again, a command failed, the run could not start. What stays broken is repeated once a day. When all is well, smoker is silent. A message that did not get through is sent after the next run.

A message groups what broke by application, and the same reason takes one line. When something broke, the text is followed by the page that `--html` writes:

```
🔴 shop dev: 3 of 40 broken
Passed 37, skipped 2, 4 min 10 s

iPhone
✗ Cart: A person adds a thing and changes their mind
POST /cart: expected 201, got 500 (server error)
and 2 more with the same error

Details are in the file.
```

## Language

Reports and messages are in the `language` of `smoker.yaml`, English by default. `en` and `ru` are built in.

Another language is the file `lang/<code>.yaml` in the project, the code stays as it is. Take the keys and the words in `{braces}` from [en.yaml](internal/lang/en.yaml). What the file does not have stays in English, and `smoker check` lists it. The same file changes single texts of a built-in language.

```yaml
# lang/uz.yaml
works_again: "Yana ishlayapti: {count}"
```

The names of scenarios and cases stay as they are in the project. Mistakes in the project files and the log lines of `watch` are always in English.

## Personal data

Reports have `***` instead of the secrets of the environment, tokens and passwords. Emails and phones like `+998…` are hidden too. Add the fields with other personal data to `redact`: `redact: [ phone, birthday ]`.

## Connecting a project

```
my-project/
  smoker.yaml          environments, documents, shared variables and preparation
  .env.dev             secrets of the environment, keep it out of git
  profiles/ios.yaml    who sends the requests
  scenarios/…/*.yaml   what they do
```

### smoker.yaml

```yaml
name: shop
language: en                         # reports and messages
timezone: Asia/Tashkent              # of the times in the reports, UTC by default
openapi:                             # optional: without it only the expectations are checked
  file: openapi/v1.yaml
  refs: { /docs/: openapi }          # when $ref are site addresses: the folder with their files
  components: [ openapi/common.yaml ] # components that the project adds to the document when it is built
  strict: false                      # true: a difference from the document fails the case
environments:
  dev:  { base_url: https://dev.shop.example/v1, secrets: .env.dev }
  prod: { base_url: https://shop.example/v1, secrets: .env.prod, protected: true }
limits:                              # seconds or 300ms
  timeout: 30
  slow: 3                            # a slower answer is a warning
  max_pause: 1                       # pauses of a person are cut to this
  rate:                              # wait instead of running into the limits of the server
    - { match: [ POST /login ], times: 9, per: 60, by: $login }
retry: { times: 1, delay: 2, status: [ 502, 503, 504 ] }
redact: [ card_number ]              # more field names to hide in reports
vars: { login: $secret.PHONE }
given:                               # states a case can ask for
  signed_in:
    steps: [ { use: sign_in } ]
    cleanup: [ { POST /logout: 204 } ]
groups:                              # steps for use
  sign_in:
    - POST /login: 200
      body: { login: $login }
      save: { token: data.token }
```

`rate` counts only the requests of its own run. If two runs follow each other, leave a pause between them.

### Profile

```yaml
name: ios
title: iPhone                        # the name of the application in reports and messages
vars:
  device: { id: $uuid() }            # evaluated once for a case
headers: { X-Device: $device.id }
auth:                                # the first matching rule wins
  - match: [ /login, "GET /public/*" ]
    value: Basic $base64(concat(device.id, ":x"))
  - when: $token                     # as soon as the token is saved
    value: Bearer $token
```

`vars`, `groups` and `given` of a profile win over the shared ones. A client with its own API sets `base_url` and `openapi`; `base_url` may use a variable of the environment: `base_url: $tv_url`.

### Scenario

A scenario is a file with cases of one feature. Keys of a case: `title`, `given`, `steps`, `cleanup`, `repeat_for`, `run`, and notes for people: `source`, `known_problems`.

| Step | Meaning |
| --- | --- |
| `POST /login: 200` | A request and its expected status, or a list of statuses. |
| `parallel` | The requests go at the same time. |
| `use` | Insert a group. |
| `set` | Set a variable without a request. |
| `pause: 60` | How long a person thinks. Cut to `max_pause`. |
| `isolated` | Steps of another device: its profile is evaluated anew. |

| Key of a request | Meaning |
| --- | --- |
| `body`, `form`, `files`, `query`, `headers` | What to send. A file: `image: files/a.jpg` or `image: { path: files/a.jpg, type: "image/*", name: photo.jpg }`. |
| `expect` | What to check: a value or `exists`, `type`, `min`, `max`, `matches`, `contains`, `one_of`, `not`, `length`, `min_length`. In a list `contains: { id: 5 }` looks for a record with these fields. |
| `save`, `forget` | Remember and forget. `data.token` is a path in the answer, `$token` is an expression, a header is `$response.headers.x_request_id`. |
| `auth: none` | Send without authorization. |
| `slow` | Its own limit of a slow answer. |
| `within: 30` | Only for `GET`: repeat every second until the answer is as expected, but not longer than 30 seconds. For data that the server saves in the background. |

| Key next to `isolated` | Meaning |
| --- | --- |
| `with: { order: $order }` | What the other device gets. It does not see the other variables. |
| `profile: ios` | The other device works by this profile. |
| `as: friend` | The name of the other person: all the steps with it belong to the same one, who signs in once. |

`when: $token` works with any step: it runs only if the expression is true.

`repeat_for` runs a case for each record of a list, or for every combination of several lists. `run: manual` needs a person, `run: on_request` needs `--on-request`.

### Expressions

`$name`, `$device.id`, `$list.0.id`, `/user/${id}/x`, `$secret.NAME`, `$env`. A `$` sign is written as `$$`.

| Group | Functions |
| --- | --- |
| Random | `uuid`, `random_hex`, `digits` |
| Time | `now`, `now_ms`, `iso_now`, `day_start`, `day_end`, `week_start` (midnight of Monday), `date` |
| Text | `lower`, `upper`, `string`, `concat`, `base64`, `md5`, `sha1`, `sha256`, `hmac_sha256` |
| Numbers and conditions | `int`, `add`, `mul`, `not`, `eq`, `lt`, `if`, `range` |

Time is in UTC, a shift is given in seconds: `$date(now(), 18000)`. A list from a template: `{ $for: "$range(-6, 0)", $do: { day: $item } }`.

## Secrets

The secrets file has lines `NAME=value`. A variable of the process with the same name wins, and the file may be absent: then smoker takes the variables that the project mentions as `$secret.NAME`. On a server or in CI no file is needed.

Hidden in the console and in the reports:

- values of the secrets of the project, from 4 characters;
- fields whose names contain `token`, `password`, `secret`, `authorization`, `api_key` or a word from `redact`, and their values everywhere else.

Request and answer bodies are shown only for failed steps. They may contain personal data of the test account, so treat reports as internal files.

## CI

```bash
smoker check -p my-project -e dev && smoker run -p my-project -e dev --junit reports/dev.xml
```

Use test accounts only, and mark the production environment `protected`.

## Development

```bash
go vet ./... && go test -race ./...
```

| Package | What it does |
| --- | --- |
| `internal/expr` | Expressions. |
| `internal/project` | Reads the files of a project. |
| `internal/spec` | Compares answers with OpenAPI. |
| `internal/engine` | Checks the files and runs the cases. |
| `internal/report` | Console, HTML, JSON and JUnit. |
| `internal/lang` | The texts in different languages. |
| `internal/watch` | The schedule and the messages. |

## License

[MIT](LICENSE)
