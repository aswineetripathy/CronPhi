# PRD — Play Game While You Wait

Nov 27, 2026 · @aswinee

## 1. Summary

While their food is being prepared, guests can tap PLAY GAME, create or join a room with a room name and a 4-digit room PIN, and play short multiplayer games built in Godot that run in the browser. The feature is an add-on to the existing table-ordering system: it reuses the guest's verified session, and never slows down or blocks ordering.

**Goals**

- Make waiting time fun: a guest can start a game within 15 seconds of tapping PLAY GAME on restaurant Wi-Fi.
- Let friends at the same table or other tables play together using a room name and PIN.
- Keep it small: 2 games at launch, one Godot web build, one small Go game server.
- Never affect ordering: games load only when asked for and run on a separate server process.

**Non-goals (this release)**

- Chat, voice or emojis between players (avoids moderation work).
- Accounts, leaderboards, rewards or coupons for winning.
- Single-player games against the computer.
- Native apps; everything runs in the guest's browser.
- Players outside the restaurant (only guests with an active, verified table session can play).

**Key decisions**

| Decision | Choice | Why |
| --- | --- | --- |
| Who runs the game rules | The Go game server; Godot only draws the game and sends taps | One copy of the rules, players cannot see each other's cards or cheat, simple to test |
| Network link | WebSocket | The only real-time option that works in every browser and in Godot web exports |
| Godot export | Godot 4 (4.3 or newer), GDScript, single-threaded web export, Compatibility renderer | Runs on iPhone Safari and needs no special server headers; C# cannot be exported to the web in Godot 4 |
| Room PIN | A separate 4-digit PIN chosen when creating the room, **not** the table's ordering PIN | The table PIN lets a phone order onto that table's bill; sharing it with friends at other tables would let them order on your bill |
| Room storage | In memory on the game server | Rooms are short-lived; no database tables needed |
| Game name | An original name and card art, not "UNO" | UNO is a trademark of Mattel; the rules can be similar, the name and branding cannot |

## 2. User flow

A guest goes from a placed order to a running game in six steps; friends need only the room name and room PIN.

&#91;embedded content: player flow · 6 steps, 1 choice, 1 replay loop\]

The host reads the room name and PIN out to friends, who can be at the same table or another table in the restaurant. Food alerts appear in the top bar at any point without stopping the game.

## 3. Functional requirements

All requirements are P0 (needed for launch) unless marked otherwise.

**3.1 PLAY GAME button**

| ID | Requirement |
| --- | --- |
| G-01 | PLAY GAME is offered as soon as a table is seated, with no need to order first: a Play tab in the guest app's bottom bar, a card on My orders, on the table page (QR) and on the table picker. A phone that hasn't entered the table PIN is asked for it before it can play (changed 2026-11-28: groups of friends play together from the start). |
| G-02 | The button hides when the table's session closes. A game already in progress is not interrupted by food being served. |
| G-03 | Tapping it opens the game hub at `/play` inside the PWA. The Godot files are downloaded only now, never when the menu loads. |
| G-04 | The button is hidden for every outlet if the admin turns the feature off (one on/off setting in the admin console). |

**3.2 Game hub**

| ID | Requirement |
| --- | --- |
| G-10 | The hub asks for a nickname (2–12 characters), pre-filled with the guest's name from the seat request or "Guest" plus the table number. It is remembered for the session. |
| G-11 | Two choices: Create a room, Join a room. |
| G-12 | A top bar is always visible with "Back to my order" and the live order status (e.g. "2 items preparing"). |
| G-13 | While the game build downloads, a progress bar shows; if the download fails, a Retry button shows and the order screen keeps working. |

**3.3 Creating a room**

| ID | Requirement |
| --- | --- |
| G-20 | The creator picks a game, types a room name (3–16 characters: letters, digits, spaces) and a 4-digit room PIN. The PIN field is pre-filled with a random PIN the creator can change. |
| G-21 | Rejected PINs: 0000, 1234, and four identical digits. The room PIN is separate from the table's ordering PIN; the screen says "Don't use your table PIN". |
| G-22 | Room names are unique among open rooms in the outlet, ignoring upper/lower case. A taken name shows "That name is taken, try another". |
| G-23 | Room names go through a short blocked-words list; a blocked name is rejected with "Please choose another name". |
| G-24 | The creator becomes the host and lands in the lobby, which shows the room name and PIN large enough to read out to friends. |

**3.4 Joining a room**

| ID | Requirement |
| --- | --- |
| G-30 | A player types the room name and room PIN. Any guest with a verified, active table session in the same outlet can join, from any table. |
| G-31 | Errors: "Room not found", "Wrong PIN (n tries left)", "Room is full", "Game already started". |
| G-32 | 5 wrong PINs from one device lock joining for 5 minutes. |
| G-33 | Two players in one room cannot use the same nickname; a duplicate gets a number added ("Asha 2"). |

**3.5 Lobby and playing**

| ID | Requirement |
| --- | --- |
| G-40 | The lobby lists players with their table numbers and shows who is host. The host sees Start once the game's minimum players have joined. |
| G-41 | The host can remove a player from the lobby before the game starts. |
| G-42 | Each turn has a 30-second timer shown to all players. When it runs out, the server makes the default move (section 4) and play continues. |
| G-43 | A player who disconnects keeps their seat for 60 seconds and rejoins automatically when back. Their turns are auto-played meanwhile. After 60 seconds they are removed; their cards are shuffled back into the draw pile. |
| G-44 | If the host leaves, the player who joined next becomes host. |
| G-45 | When the game ends, everyone sees the winner and the host sees Play again (same players, new game) and Close room. |
| G-46 | Sound effects are off until the player taps the sound icon (browsers block sound before a tap). |

**3.6 Food alerts while playing**

| ID | Requirement |
| --- | --- |
| G-50 | When any of the player's own table items become Ready, the top bar shows "Your food is ready — it's on its way" and the phone vibrates once (where supported). |
| G-51 | When all the table's items are Served, the top bar shows "Your food is here. Enjoy!" The game continues; leaving is the player's choice. |
| G-52 | When the table's session closes (bill paid), the player is removed from the room with the message "Your table has checked out". |

**3.7 Room limits**

| ID | Requirement |
| --- | --- |
| G-60 | A room closes when it is empty, after 5 minutes with no moves, or 45 minutes after it was created, whichever comes first. Players see "Room closed". |
| G-61 | One device can be in one room at a time. |
| G-62 | The outlet can have at most 50 open rooms at once; above that, Create shows "Too many games running, try again in a minute". |

## 4. Games at launch

Two turn-based games ship first: an UNO-style card game for groups and a quick two-player game. Turn-based games fit a waiting time of 10–25 minutes, tolerate slow Wi-Fi, and keep the server simple.

|  | Colour Clash (working name) | Four in a Row |
| --- | --- | --- |
| Players | 2–6 | 2 |
| Typical length | 8–15 min | 2–4 min |
| Starts | Random player | Random player |
| Default move on timeout | Draw 1 card, turn passes | Drop in the open column nearest the centre |

**4.1 Colour Clash rules (server enforces all of them)**

1. Deck of 108 cards. Each of 4 colours (red, yellow, green, blue) has one 0, two each of 1–9, two Skip, two Reverse and two Draw Two. Plus 4 Wild and 4 Wild Draw Four.
2. Each player is dealt 7 cards. The top card of the pile starts the discard pile; if it is an action or Wild card, it goes back into the pile, the pile is shuffled and a new card is turned.
3. On your turn, play one card that matches the top card's colour, number or symbol, or play a Wild. Playing a Wild includes choosing the next colour.
4. Skip: the next player loses their turn. Reverse: direction changes (with 2 players it works like Skip). Draw Two: the next player draws 2 and loses their turn. Wild Draw Four: you choose the colour; the next player draws 4 and loses their turn. It can be played at any time.
5. No stacking: a Draw Two cannot be answered with another Draw Two.
6. If you cannot or choose not to play, draw 1 card. If it is playable you may play it straight away; otherwise your turn ends.
7. When the draw pile is empty, the discard pile except its top card is shuffled into a new draw pile.
8. A player with one card left gets a "1 card" badge shown to everyone automatically (no call-out rule).
9. The first player with no cards wins. One round per game.

Cards are drawn in original art with the game's own name; the UNO name, logo and card design are not used.

**4.2 Four in a Row rules**

1. A 7-column, 6-row board. Players take turns dropping one disc into a column that is not full; it falls to the lowest empty space.
2. Four of your discs in a line (across, down or diagonally) wins.
3. A full board with no line is a draw.

**4.3 Adding games later**

A new game is one new scene in the same Godot project plus one new rules package on the Go game server, behind the same room and message system. Good next candidates: a Ludo-style board game (2–4 players) and a word-guessing game. Real-time action games are out of scope because Wi-Fi lag would make them unfair.

## 5. Architecture and tech choices

One new Go process (the game server) and one new PWA page are added; the existing backend gains a single endpoint and no new database tables.

&#91;embedded content: architecture · 1 new server, 1 new page, no new database\]

Food alerts come from the PWA's existing order WebSocket, so the game server never needs to know about orders.

| Part | Choice | Notes |
| --- | --- | --- |
| Game engine | Godot 4, version 4.3 or newer (use the current stable release) | 4.3 added single-threaded web export, which runs on iPhone Safari and needs no special server headers |
| Game code | GDScript | Godot 4 projects written in C# cannot be exported to the web |
| Renderer | Compatibility (WebGL 2), 2D only | The only renderer the web export supports |
| Export | Single-threaded (Thread Support off); custom export template with 3D disabled to cut file size | One Godot project containing every game as its own scene |
| Godot networking | `WebSocketPeer` with the JSON messages in section 6 | Browsers block raw TCP/UDP, so Godot's ENet-based multiplayer cannot be used; the server is Go, not Godot |
| Embedding | Godot runs in a same-origin `iframe` inside the PWA's `/play` page | Keeps Godot's scripts away from the ordering pages; the top bar stays outside the game |
| Game server | Go, a separate binary (`gamesvc`) in the same repository; same WebSocket library as the backend (`github.com/coder/websocket`) | One goroutine owns each room's state, so rooms need no shared locks; a mutex guards only the room-name list |
| Ticket signing | Ed25519 (`crypto/ed25519` in Go's standard library) | Backend signs with its private key; game server checks with the public key |
| Session-closed events | The existing event fan-out (Redis pub/sub or Postgres `LISTEN/NOTIFY`, whichever the backend uses) |  |
| Static files | Existing web server or CDN; `.wasm` served as `application/wasm`; files pre-compressed with Brotli | Godot expects exported files to keep the names they were exported with |
| Hosting | One game server instance; the load balancer sends `/games/ws` to it | Enough for many outlets; to scale later, route by outlet ID |
| Testing | Go unit tests for every rule; Go bot clients for the 300-connection load test; manual tests on real phones |  |

## 6. Rooms and message protocol

The server sends each player the full game state, as that player may see it, after every change; the client never patches state itself, so a dropped or late message fixes itself on the next update.

**6.1 Room states**

| State | Meaning | Moves to |
| --- | --- | --- |
| `lobby` | Players joining; host can start or remove players | `playing` (host starts), `closed` |
| `playing` | A game is running; no one can join | `finished` (someone wins or a draw), `closed` |
| `finished` | Result shown | `playing` (host taps Play again), `closed` |
| `closed` | Room removed from memory; its name is free again | — |

A room goes to `closed` when the host taps Close room, the last player leaves, 5 minutes pass with no move, or 45 minutes pass since it was created. If players drop below the game's minimum during `playing`, the remaining player wins and the room goes to `finished`.

**6.2 Game ticket (how a guest proves who they are)**

1. The PWA calls the existing backend: `POST /api/v1/guest/sessions/{id}/game-ticket` with the nickname. It succeeds only for a verified device in an active session.
2. The backend returns a signed ticket (Ed25519) holding outlet ID, session ID, device ID, table number, nickname and an expiry 2 hours ahead.
3. The game page hands the ticket to Godot through `JavaScriptBridge`; Godot sends it in its first WebSocket message, never in the URL.
4. The game server checks the signature with the backend's public key. It never calls the database.
5. When a table session closes, the backend publishes its existing `session.closed` event; the game server listens and removes that session's players (G-52).

**6.3 Messages**

JSON text frames over `wss://<outlet-domain>/games/ws`. Every message has a type `t`. Client-to-server messages that change a game carry the state `version` they were based on; a stale version is rejected and the client simply waits for the next state.

| Direction | Type | Fields | Notes |
| --- | --- | --- | --- |
| Client → server | `hello` | ticket | Must be first; anything else closes the socket |
| Client → server | `room.create` | game, name, pin | Server checks rules G-20 to G-23 |
| Client → server | `room.join` | name, pin | Counts wrong PINs per device (G-32) |
| Client → server | `room.leave` | — |  |
| Client → server | `room.kick` | player\_id | Host only, lobby only |
| Client → server | `room.start` / `room.rematch` / `room.close` | — | Host only |
| Client → server | `game.action` | version, action | Colour Clash: `{play: card_id, colour?}` or `{draw: true}` or `{pass: true}` (only after drawing). Four in a Row: `{column: 0–6}` |
| Server → client | `welcome` | player\_id, current room if rejoining |  |
| Server → client | `room.state` | room name, game, players (nickname, table, host, connected), state | Sent on every lobby change |
| Server → client | `game.state` | version, whose turn, turn deadline, top card and colour, own hand, other players' card counts, direction, last move, winner | Each player gets their own copy; other players' cards are never sent |
| Server → client | `error` | code, message | e.g. `room_not_found`, `wrong_pin`, `pin_locked`, `room_full`, `not_your_turn`, `illegal_move`, `stale_version` |
| Server → client | `room.closed` / `kicked` | reason |  |
| Both | `ping` / `pong` | — | Every 20 s; no reply for 45 s = disconnected |

The PIN is never sent back to any client except the host's own lobby screen. Room PINs are compared in constant time.

## 7. Performance, security and edge cases

The games must load fast on restaurant Wi-Fi, run smoothly on mid-range phones, and never take anything away from ordering.

**7.1 Performance targets**

| Measure | Target | How |
| --- | --- | --- |
| First download of the game build | Under 10 MB compressed (measure on the first build) | One Godot project for all games; custom export template with 3D disabled; files served pre-compressed (Brotli) |
| Opening games a second time | Under 3 s | Service worker caches the build; file names carry a version so updates download once |
| Move shown on all players' screens | p95 under 300 ms on restaurant Wi-Fi | Small JSON messages; server-side rules in Go |
| Frame rate | 60 fps target, never below 30 fps, on phones up to 4 years old | 2D only; Compatibility renderer; low-processor mode so the screen redraws only when something changes (saves battery) |
| Server load | 50 rooms × 6 players = 300 connections per outlet | One small Go process; each room's state is a few KB in memory |
| Effect on ordering | None | Godot loads only after PLAY GAME; game server is a separate process; if it is down, ordering still works and the hub shows "Games are unavailable right now" |

**7.2 Security and privacy**

- Only guests with a verified, active table session can play (signed ticket, 2-hour expiry).
- Room PIN: 5 wrong tries per device → 5-minute lock; 20 wrong tries on one room from any devices → the room stops accepting joins for 5 minutes and the host sees why.
- The server holds all hidden information (hands, draw pile); cards are shuffled with Go's `crypto/rand`. Clients only receive what their player may see.
- Every move is checked against the rules on the server; illegal moves are rejected.
- Limits per connection: 10 messages per second, 4 KB per message.
- No chat. Nicknames and room names pass a blocked-words list.
- Nothing is written to a database. Nicknames and table numbers live in memory only while the room exists. Logs record room IDs, never PINs or tickets.

**7.3 Edge cases**

| Situation | Required behaviour |
| --- | --- |
| Two people create the same room name at the same moment | The server handles creates one at a time; the second gets "That name is taken". |
| Phone locks or the browser goes to the background | Socket drops; the player keeps their seat for 60 s and rejoins automatically (G-43). |
| Same guest opens games in two tabs | The newer connection replaces the older one, which shows "Opened in another tab". |
| Phone without WebGL 2 or WebAssembly | The hub checks before downloading and shows "This phone's browser can't run the games"; ordering is unaffected. |
| Download interrupted | Retry button; files already downloaded are reused. |
| A player's table checks out mid-game | That player is removed (G-52); the game continues if enough players remain. |
| Players drop below the game's minimum | The remaining player wins (section 6.1). |
| Game server restarts | Rooms are lost; players see "Games were restarted. Please create a new room." Deploy the game server outside busy hours. |
| Guest orders more food during a game | Nothing changes in the game; the button stays visible because items are waiting again. |
| Feature switched off by admin during a game | Running games finish; no new rooms can be created. |

## 8. Build plan and open questions

The feature takes about 5 weeks for one Go developer and one Godot developer working in parallel. The simple game goes first to prove the full pipeline end to end.

| Week | Go (game server + backend) | Godot + PWA | Done when |
| --- | --- | --- | --- |
| 1 | Game server skeleton: tickets, rooms, PINs, lobby messages; ticket endpoint in the existing backend | Godot project, single-threaded web export, hosting and caching; game hub page in the PWA | Two phones can create and join a room |
| 2 | Four in a Row rules with unit tests | Four in a Row scene | A full Four in a Row game plays on two phones |
| 3–4 | Colour Clash rules with unit tests (fixed shuffle seeds so every rule can be replayed) | Colour Clash scene: hand, discard pile, colour picker, turn timer | A 6-player game runs to a winner |
| 5 | Timeouts, reconnects, room limits, `session.closed` handling; load test of 300 connections | Food alerts in the top bar, sound toggle; testing on iPhone Safari, Android Chrome and Samsung Internet | All targets in section 7.1 met; pilot in one outlet |

**Open questions**

- [ ] Room PIN: this PRD uses a new 4-digit PIN the room creator chooses, not the table's ordering PIN (reason in section 1). Confirm.
- [ ] Should friends at **other tables** be able to join, or only people at the same table? This PRD allows any table in the same restaurant.
- [ ] Final name and card art for the UNO-style game.
- [ ] Should PLAY GAME stay available after all the food is served (e.g. for dessert waits), or only while items are waiting, as written here?
