# SixM Server · Alpha

Dedicated relay and RP state for SixM, an experimental GTA VI FreeWorld roleplay project. The server coordinates sessions and shared state. It does not run the GTA process, host the stock map, or implement FiveM script compatibility.

**Status as of 11 December 2026:** core joining and a stationary Garage prototype work. This is not a production-ready multiplayer framework. Treat game-client observations, hosted protocol simulations, and local tests as separate evidence.

## What's working

| Feature | Test stage | Result |
| --- | --- | --- |
| Password-protected London lobby | Two real GTA clients; hosted checks | Both players joined the same lobby in-game. The main lobby is configured for 12 slots; that is not a 12-player GTA test. |
| RP identity and character storage | Real profile selection; isolated PostgreSQL restart test | Saved RP profiles load through the server. The isolated test confirmed the same owner and garage ID survived a database restart. |
| Main-lobby profile car ownership | Real GTA host test and ownership checks | The test car was linked to the server-side RP profile. The legacy F6 route still depends on the first connection's driver slot. |
| London Garage spawn/despawn | Real GTA test of the first-player menu in Alpha 49 | The in-game Garage buttons spawned and despawned the stationary fixture. |
| Garage access for either player | Two simulated clients on hosted London, Alpha 50 | Each client could spawn and despawn its own stationary fixture, and both saw matching server IDs. Another player could not remove it. The non-host's menu still needs a real GTA retest. |
| Exact retirement and respawn | Local tests and hosted two-client simulation | Removal targets the exact spawned car ID. Both clients acknowledge retirement before the next incarnation; the room stays connected. |

## Partial or experimental

| Feature | Test stage | Limitation |
| --- | --- | --- |
| Ambient traffic and NPC suppression | Real GTA tests on separate sweep builds | The moving sweep cleared many entities and could preserve the identified player car. Larger radius/interval changes let some NPCs return, and police and train spawns needed separate handling. This is not proof of an empty map. The main London profile-car release does not enable the area sweep. |
| Shared car control and passenger state | Earlier GTA playtests and isolated protocol tests | Earlier builds showed visible shared cars and seating, but high-speed jitter, map-open freezes, and duplicate/seat issues were reported. The Garage test is intentionally locked and stationary and is not a driving test. |
| Roleplay economy and jobs | Server-side scaffolding | The main relay does not enable live courier work. Full jobs, banking, and inventory are not shipped features. |
| Garage canary persistence | Isolated test service | one active car per room, a two-client cap, and disposable in-memory profiles. It is separate from main London and does not persist on service restart. |
| Portable client setup and pipeline cache | Windows build and launcher tests | Alpha 50b restores verified Larp fallback. Cache selection is tested in software; repeated GTA launches on the second PC are not yet confirmed. |

## Not verified or not implemented

- Real 8–12 player sessions, long-running load and soak, driving with the new Garage car, authoritative GTA physics, and correct seat transfer under reconnects.
- Reliable synchronization of outfits, climbing, jumping, emotes, and vehicle-entry animations across real clients.
- A completely empty world under all conditions; the server cannot by itself prevent GTA client-side generator spawns.
- Production moderation, proximity voice, production account hardening, automated restore drills, and FiveM resource/script compatibility.
- Automatic first-run game setup for all GPU vendors or all Windows/GTA versions.

## Source layout and testing

[SixM server source snapshot](SixM-Server-Alpha-50-source.zip) separates the main London relay, the Garage canary, and the solo-sweep code. These are different modes, not one merged production release. Extract the archive and see its `README.md` for build commands and configuration. The current production deployment and the live canary are unchanged by this snapshot.

Please report the build, whether the evidence is GTA or simulation, number of players, and the steps to reproduce. Redact passwords, account data, and log paths containing personal information. Do not attach game binaries, stock assets, save files, or shader caches.
