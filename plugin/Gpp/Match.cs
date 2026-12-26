using Microsoft.Extensions.Logging;
using CounterStrikeSharp.API;
using CounterStrikeSharp.API.Core;
using CounterStrikeSharp.API.Core.Attributes.Registration;
using CounterStrikeSharp.API.Modules.Cvars;
using CounterStrikeSharp.API.Modules.Timers;
using CounterStrikeSharp.API.Modules.Utils;

namespace Gpp;

// Ready -> knife -> sides -> live -> over.
//
// The server stays open - anyone may walk in and pick a side once the pug is live - and there are no round
// backups, so a match that breaks mid-way cannot be restored. That is a choice, not an omission.
//
// Three cvars are the whole phase machine as far as the engine is concerned: a held warmup
// (mp_warmup_start + mp_warmuptime 9999 + mp_warmup_pausetimer 1, from warmup.cfg) is "not playing",
// mp_warmup_end + mp_restartgame starts a round for real, and mp_halftime/mp_maxrounds let the engine run
// the sides. Everything below is about which cfg is exec'd when, and who is allowed to say "go".
public enum MatchPhase
{
    None,
    Ready,
    Knife,
    SideChoice,
    Live,
    Over,
}

public partial class Gpp
{
    private MatchPhase _matchPhase = MatchPhase.None;

    // Unix seconds, and the stats key for the match.
    private long _matchId;
    private string _matchMap = "";
    private DateTime _matchStartedAt;

    // Which side team1 is on. The draft puts team1 on CT, .switch and every half swap flip it, and
    // everything that has to turn "team1" into "a side" (or back) goes through here.
    private CsTeam _team1Side = CsTeam.CounterTerrorist;

    private string _team1Name = "team1";
    private string _team2Name = "team2";

    // Seconds the engine's own restart after exec'ing live.cfg takes. A demo started before that restart
    // is lost, so the demo waits it out.
    private const float LiveRestartSeconds = 1.0f;

    internal bool MatchRunning => _matchPhase != MatchPhase.None;

    private void HookMatch()
    {
        // The knife round is decided here, before the round end is sent on, so the end-of-round panel and
        // its sound name the side that actually won the knives rather than the side the engine scored.
        // The win panel event would be the obvious place and is not available: EventCsWinPanelRound does
        // not fire in CS2, so round end is the only hook for it.
        // [SOURCE: a third-party pug plugin, MatchZy 0.9.1 MatchZy.cs EventRoundEnd pre-hook,
        //  EventHandlers.cs:130, read 2026-10-19]
        RegisterEventHandler<EventRoundEnd>((@event, _) =>
        {
            if (_matchPhase != MatchPhase.Knife) return HookResult.Continue;

            var side = DetermineKnifeSide(out string why);
            @event.Winner = (int)side;
            @event.Reason = side == CsTeam.CounterTerrorist ? 8 : 9;
            // Not inside the event: finishing the knife round execs a cfg and starts timers.
            AfterTick(() => FinishKnifeRound(side, why));
            return HookResult.Changed;
        }, HookMode.Pre);

        // Post: the half swaps, so team1 is still team1 afterwards.
        RegisterEventHandler<EventRoundEnd>((@event, _) =>
        {
            if (_matchPhase == MatchPhase.Live && IsSideSwapRound())
            {
                _team1Side = _team1Side == CsTeam.CounterTerrorist ? CsTeam.Terrorist : CsTeam.CounterTerrorist;
                Logger.LogInformation("Half swap: {Team} is now {Side}.", _team1Name,
                    _team1Side == CsTeam.CounterTerrorist ? "CT" : "T");
                AfterTick(TimeTheHalftime);
            }
            return HookResult.Continue;
        }, HookMode.Post);

        // The match is over. This fires for any match the engine ends, including one nobody here started,
        // which is why everything below it is safe to run from an idle server.
        RegisterEventHandler<EventCsWinPanelMatch>((_, _) =>
        {
            AfterTick(FinishMatch);
            return HookResult.Continue;
        });

        RegisterEventHandler<EventRoundStart>((_, _) =>
        {
            // Whoever took a side mid-match and was promised the next round. The engine spawns a late
            // joiner it placed itself; one the plugin placed is not reliably on that list, and the player
            // sits dead through the round they were told they would play - which is the whole complaint
            // the mid-match join was meant to answer, arriving one step later.
            AfterTick(SpawnWhoeverTookASideMidMatch);

            // The warmup the hand-back opened has started its first round. Anyone the match left dead is
            // still dead in it, and this is the only moment that is true and fixable.
            if (_respawnTheDeadNextRound && !MatchRunning)
            {
                AfterTick(RespawnWhoeverTheMatchLeftDead);
            }

            // Round one, freeze time: hold it while the losing side sorts out Discord. Not from GoLive
            // itself, because the restart it runs has not happened yet at that point.
            if (_matchPhase == MatchPhase.Live && !_openingDone && (GameRules()?.TotalRoundsPlayed ?? 1) == 0)
            {
                _openingDone = true;
                AfterTick(StartOpeningPause);
            }

            // The harness: even sides, then the sweep once the room is not being asked for anything.
            if (_matchPhase == MatchPhase.Live && TestRunning)
            {
                AfterTick(BalanceTestBots);
                SweepTestBotsWhenReady();
            }

            // Asserted here rather than at go-live, because `exec` queues a cfg's contents *behind*
            // whatever is sent after it: a line sent at go-live loses to live.cfg's own. The clinch is
            // the engine's again, and the end-of-match screen it puts up is held for post_match_seconds.
            if (_matchPhase == MatchPhase.Live)
            {
                Server.ExecuteCommand("mp_match_can_clinch 1;mp_match_restart_delay "
                    + Math.Max(1, Config.Match.PostMatchSeconds));
                SilenceTheHalftimeAnthem();
            }
            return HookResult.Continue;
        });

        // Going live ends the warmup, which is the moment the ready panel has nothing left to ask for.
        RegisterEventHandler<EventRoundAnnounceMatchStart>((_, _) =>
        {
            StopReadyHud();
            return HookResult.Continue;
        });

        HookMatchStats();
    }

    // Everything a pug phase must not have running underneath it. These are GPP's own match commands now,
    // so the guard is about the vote and the draft, not about another plugin.
    private static readonly string[] GuardedCommands =
    [
        "css_ready", "css_unready", "css_notready", "css_forceready", "css_start", "css_force",
        "css_forcestart", "css_stay", "css_switch", "css_swap", "css_pause", "css_unpause", "css_tech",
    ];

    private void HookGuardedCommands()
    {
        foreach (var command in GuardedCommands)
        {
            AddCommandListener(command, OnGuardedCommand, HookMode.Pre);
        }
    }

    private HookResult OnGuardedCommand(CCSPlayerController? player, CounterStrikeSharp.API.Modules.Commands.CommandInfo command)
    {
        if (_phase == PugPhase.Idle) return HookResult.Continue;

        string what = _phase switch
        {
            PugPhase.MapVote => "map vote",
            PugPhase.LastCall => "captain sign-up",
            _ => "draft",
        };
        if (player != null && player.IsValid)
        {
            player.PrintToChat(Prefix() + $"Not now - a {what} is running. An admin can !pug cancel.");
        }
        return HookResult.Stop;
    }

    // --- cfgs -------------------------------------------------------------------------------------

    // exec is fire and forget: the console says nothing a plugin can read, and a missing file is a warning
    // in the server log and no cvars changed. So a missing cfg falls back to the handful of settings the
    // phase cannot do without, rather than carrying on with whatever the last phase left behind.
    private void ExecPhaseCfg(string relativePath, string fallback, string what)
    {
        string absolute = Path.Join(Server.GameDirectory, "csgo", "cfg", relativePath);
        if (File.Exists(absolute))
        {
            Server.ExecuteCommand($"exec {relativePath}");
            return;
        }

        Logger.LogWarning("{What} config {Path} is missing - using built-in defaults. Copy examples/cfg/gpp "
            + "into csgo/cfg/gpp.", what, absolute);
        Server.ExecuteCommand(fallback);
    }

    // A held warmup: warmup running, its clock stopped, nobody scoring. This is the state an idle pug
    // server sits in, and the one the ready phase and the side choice are played out in.
    //
    // mp_freezetime 0 is load-bearing. The warmup clock is paused, and a paused clock does not count a
    // freeze period down either - so a round started in here with live.cfg's mp_freezetime 20 still in
    // place freezes everybody where they stand, for good. That is what a called match looked like from
    // inside: a warmup that worked in every way except that nobody could move.
    private const string WarmupFallback =
        "mp_autoteambalance 0;mp_limitteams 0;mp_maxmoney 16000;mp_startmoney 16000;mp_free_armor 0;"
        + "mp_freezetime 0;mp_ignore_round_win_conditions 0;mp_warmup_start;mp_warmuptime 9999;"
        + "mp_warmup_pausetimer 1";

    private const string KnifeFallback =
        "mp_ct_default_secondary \"\";mp_t_default_secondary \"\";mp_free_armor 1;mp_freezetime 10;"
        + "mp_give_player_c4 0;mp_maxmoney 0;mp_respawn_immunitytime 0;mp_respawn_on_death_ct 0;"
        + "mp_respawn_on_death_t 0;mp_roundtime 1.92;mp_roundtime_defuse 1.92;mp_roundtime_hostage 1.92;"
        + "mp_round_restart_delay 3;mp_team_intro_time 0;mp_warmup_pausetimer 0";

    private const string LiveFallback =
        "mp_maxrounds 24;mp_halftime 1;mp_overtime_enable 1;mp_overtime_maxrounds 6;mp_freezetime 15;"
        + "mp_maxmoney 16000;mp_startmoney 800;mp_roundtime 1.92;mp_roundtime_defuse 1.92;"
        + "mp_free_armor 0;mp_give_player_c4 1;mp_autoteambalance 0;mp_limitteams 0;"
        // Both of these are the halftime anthem: the intros off so the half is not shortened to under
        // the length of the song, and the MVP award back on for an ordinary round. Without them here a
        // missing live.cfg is a match that plays music over every halftime.
        + "mp_team_intro_type none;sv_nomvp 0;"
        + "mp_warmup_pausetimer 0";

    internal void ExecWarmupCfg()
    {
        ExecPhaseCfg(Config.Match.WarmupCfg, WarmupFallback, "Warmup");
        SweepStrayBots();
    }

    // The stray-bot sweep that used to be a bot_quota 0 line in warmup.cfg. It is here instead because
    // the order matters and a cfg cannot express it: dropping the quota while bots are on the server
    // makes the engine trim the surplus itself, and it counts the GOTV client as a bot, so the trim takes
    // SourceTV with it and the pug's demo stops recording. Measured on this server: "execing
    // gpp/warmup.cfg" followed by "SourceTV kicked by Console" in the same second, with ten bots in the
    // room. Kicking by name first leaves the quota nothing to trim.
    //
    // A test run owns the quota itself (TopUpTestBots), so this keeps its hands off one.
    // [SOURCE: measured on this server 2026-11-07]
    private void SweepStrayBots()
    {
        if (BotsCountAsPlayers && _botTarget > 0) return;
        KickTestBots();
        Server.ExecuteCommand("bot_quota_mode normal;bot_quota 0;bot_join_after_player 1");
    }

    // --- starting ---------------------------------------------------------------------------------

    // Called when the draft finishes. The teams are already on their sides; this is the match around them.
    private void StartMatch(string mapLabel)
    {
        _matchPhase = MatchPhase.Ready;
        _matchId = DateTimeOffset.UtcNow.ToUnixTimeSeconds();
        _matchMap = mapLabel;
        _matchStartedAt = DateTime.UtcNow;
        _team1Side = CsTeam.CounterTerrorist;
        _knifeDone = false;
        _moveSide = SideOf(2);
        _team1Name = TeamName(_captain1);
        _team2Name = TeamName(_captain2);
        ResetPauses();
        ClearStats();
        _openingDone = false;

        // Nobody starts a round with a warped camera or a spun view.
        ClearFunEffects();

        // The draft ran with the round held still (mp_ignore_round_win_conditions 1, warmup ended). The
        // ready phase wants the opposite: a warmup people can shoot in, going nowhere until they ready up.
        ExecWarmupCfg();
        Server.ExecuteCommand($"mp_teamname_1 \"{_team1Name}\";mp_teamname_2 \"{_team2Name}\";"
            + "mp_autoteambalance 0;mp_limitteams 0;mp_ignore_round_win_conditions 0");

        MoveDiscordTeams();
        StartReadyPhase();
        Prompt($"Teams set on {mapLabel}.", ".ready", Everybody);
        StartReadyHud(mapLabel);
    }

    // --- knife ------------------------------------------------------------------------------------

    // Everybody readied. Either the knife round for sides, or straight to live - and straight to live is
    // also the way out of the optional second ready check, which happens after the knife round is over.
    private void StartKnifeOrLive()
    {
        if (!Config.KnifeRound || _knifeDone)
        {
            GoLive();
            return;
        }

        _matchPhase = MatchPhase.Knife;
        StopReadyHud();
        ExecPhaseCfg(Config.Match.KnifeCfg, KnifeFallback, "Knife");
        // The knife round is a real round: warmup off, scores on, and a restart so everyone spawns into it.
        Server.ExecuteCommand("mp_ignore_round_win_conditions 0;mp_restartgame 1;mp_warmup_end");
        Announce($"{Colorize("{green}")}KNIFE!{Colorize("{default}")} Winner picks the side to start on.");
        StartMatchHud();
    }

    // Alive players decide it, then total health, then a coin flip - the engine's own round winner is no
    // use because a knife round that runs out of time has no winner at all.
    // [SOURCE: a third-party pug plugin, MatchZy 0.9.1 Utility.cs DetermineKnifeWinner, read 2026-10-19]
    private CsTeam DetermineKnifeSide(out string why)
    {
        var (ctAlive, ctHealth) = SideStanding(CsTeam.CounterTerrorist);
        var (tAlive, tHealth) = SideStanding(CsTeam.Terrorist);

        int winner = MatchRules.KnifeWinner(ctAlive, ctHealth, tAlive, tHealth);
        if (winner == 0)
        {
            why = "dead even - coin flip";
            return _rng.Next(2) == 0 ? CsTeam.CounterTerrorist : CsTeam.Terrorist;
        }

        why = ctAlive != tAlive ? $"{Math.Max(ctAlive, tAlive)} left standing" : "more health left";
        return winner == MatchRules.CtTeam ? CsTeam.CounterTerrorist : CsTeam.Terrorist;
    }

    private void FinishKnifeRound(CsTeam winner, string why)
    {
        if (_matchPhase != MatchPhase.Knife) return;

        _knifeDone = true;
        _knifeSide = winner;
        // The losers move in Discord: the winners picked the side they wanted and stay where they are.
        _moveSide = (CsTeam)MatchRules.MovingSide((int)winner);
        _matchPhase = MatchPhase.SideChoice;

        // Back to a held warmup while they decide, so the next round does not start without them.
        ExecWarmupCfg();

        string name = SideName(winner);
        Announce($"{Colorize("{green}")}{name}{Colorize("{default}")} won the knife ({why}).");
        Prompt("Pick a side.", ".stay or .switch", $"{name} only");
        StartMatchHud();
        StartSideClock();
    }

    // Thirty seconds to call it, then the side they are already standing on.
    //
    // A side choice that waits forever is a pug that waits forever: the winning captain can be loading,
    // arguing in voice, or - on a test server - a bot that will never type anything. Staying is the
    // choice that changes nothing, so it is the safe thing to do when nobody says otherwise.
    private const int SideChoiceSeconds = 90;

    internal int _sideSecondsLeft;

    private CounterStrikeSharp.API.Modules.Timers.Timer? _sideTimer;

    private void StartSideClock()
    {
        _sideSecondsLeft = SideChoiceSeconds;
        _sideTimer?.Kill();
        _sideTimer = AddTimer(1.0f, () =>
        {
            if (_matchPhase != MatchPhase.SideChoice)
            {
                AfterTick(StopSideClock);
                return;
            }
            if (--_sideSecondsLeft > 0) return;

            AfterTick(() =>
            {
                StopSideClock();
                if (_matchPhase != MatchPhase.SideChoice) return;
                Announce("No call in 30s - staying.");
                ChooseSide(null, stay: true);
            });
        }, CounterStrikeSharp.API.Modules.Timers.TimerFlags.REPEAT);
    }

    private void StopSideClock()
    {
        _sideTimer?.Kill();
        _sideTimer = null;
        _sideSecondsLeft = 0;
    }

    // The side that won the knife round, while the choice is open.
    private CsTeam _knifeSide = CsTeam.None;

    // Set once the knife round has been played, so a ready check after it does not start another one.
    private bool _knifeDone;

    // Set once round one's opening pause has been done, so it is not run again at every restart.
    private bool _openingDone;

    private (int alive, int health) SideStanding(CsTeam side)
    {
        int alive = 0;
        int health = 0;
        foreach (var player in Utilities.GetPlayers())
        {
            if (!player.IsValid || player.IsHLTV || player.Team != side) continue;
            var pawn = player.PlayerPawn.Value;
            if (pawn == null || pawn.Health <= 0) continue;
            alive++;
            health += pawn.Health;
        }
        return (alive, health);
    }

    [ConsoleCommand("css_stay", "Keep the side you won the knife round on")]
    public void OnStayCommand(CCSPlayerController? player, CounterStrikeSharp.API.Modules.Commands.CommandInfo command) =>
        AfterTick(() => ChooseSide(player == null || !player.IsValid ? null : PlayerBySteamId(Id(player)), stay: true));

    [ConsoleCommand("css_switch", "Take the other side after the knife round")]
    [ConsoleCommand("css_swap", "Take the other side after the knife round")]
    public void OnSwitchCommand(CCSPlayerController? player, CounterStrikeSharp.API.Modules.Commands.CommandInfo command) =>
        AfterTick(() => ChooseSide(player == null || !player.IsValid ? null : PlayerBySteamId(Id(player)), stay: false));

    // .stay / .switch, from a player on the winning side or from the console.
    internal void ChooseSide(CCSPlayerController? player, bool stay)
    {
        if (_matchPhase != MatchPhase.SideChoice)
        {
            if (player != null && player.IsValid) player.PrintToChat(Prefix() + "Nothing to pick a side for.");
            return;
        }

        // The winning side's captain calls it, or the console does. Not an admin on the other side -
        // that is a captain's call, not a permission - and by default not the captain's team-mates
        // either, because five people typing .switch at once is a side picked by reaction time.
        bool console = player == null || !player.IsValid;
        if (!console && player!.Team != _knifeSide)
        {
            player.PrintToChat(Prefix() + $"Not your call - {SideName(_knifeSide)} won the knife.");
            return;
        }
        if (!console && Config.Match.SideChoiceCaptainOnly && Id(player!) != WinningCaptain())
        {
            player!.PrintToChat(Prefix() + $"{Name(WinningCaptain())} picks the side for your team.");
            return;
        }

        StopSideClock();

        // Named before the swap: afterwards the winning side is the other team's.
        string chooser = SideName(_knifeSide);
        if (stay)
        {
            Announce($"{chooser} stays.");
        }
        else
        {
            // mp_swapteams moves the players; the side each drafted team is on has to follow it here,
            // because nothing else tracks who team1 is once they are not on CT any more.
            Server.ExecuteCommand("mp_swapteams");
            _team1Side = _team1Side == CsTeam.CounterTerrorist ? CsTeam.Terrorist : CsTeam.CounterTerrorist;
            _moveSide = (CsTeam)MatchRules.OtherSide((int)_moveSide);
            Announce($"{chooser} switches sides.");
        }

        _knifeSide = CsTeam.None;

        // A frame later either way: this is called from a chat hook, and both branches exec a cfg.
        if (Config.Match.ReadyAfterSides)
        {
            AfterTick(() =>
            {
                _matchPhase = MatchPhase.Ready;
                ExecWarmupCfg();
                StartReadyPhase();
                Prompt("Sides are set - last ready before we go live.", ".ready", Everybody);
                StartReadyHud(_matchMap);
            });
            return;
        }
        AfterTick(GoLive);
    }

    // The captain of the side that won the knife round. The draft's captains are team1's and team2's, and
    // which of those is on the winning side depends on where the sides are at the time.
    private ulong WinningCaptain() => _knifeSide == _team1Side ? _captain1 : _captain2;

    // --- live -------------------------------------------------------------------------------------

    private void GoLive()
    {
        _matchPhase = MatchPhase.Live;
        ForgetNewPlayerMoney();
        StopReadyHud();
        StopReadyPhase();
        ExecPhaseCfg(Config.Match.LiveCfg, LiveFallback, "Live");

        // live.cfg ends the warmup; the restart is what starts round 1 with everyone's money and score at
        // zero. mp_match_end_restart stays *off*: a map reload at the end of a match drops everybody back
        // through a loading screen for no reason. FinishMatch opens a warmup instead, in place.
        Server.ExecuteCommand("mp_ignore_round_win_conditions 0;mp_restartgame 1;mp_warmup_end;"
            + "mp_match_end_restart false");

        ResetDrawVote();
        CaptureStatsBaseline();
        RecordMatchStart();

        Announce($"{Colorize("{green}")}LIVE! LIVE! LIVE!{Colorize("{default}")} "
            + $"{_team1Name} ({(_team1Side == CsTeam.CounterTerrorist ? "CT" : "T")}) vs {_team2Name}.");

        // Nothing is being asked of anyone now, so the overlay comes down and stays down until a pause.
        StopMatchHud();

        // Credit goes last or it is not read. With the Discord hold on, the last thing printed at
        // go-live is that hold, so the credit waits for it to finish and lands when play starts.
        if (Config.Match.OpeningPauseSeconds <= 0) AnnounceCreditLast();
    }

    // The last two lines in chat when a match starts.
    // A second behind whatever else is being said, so it is the last thing in chat whichever order the
    // engine and the plugin got their lines out in - the point of it is to be the line still on screen.
    internal void AnnounceCreditLast() => AddTimer(1.0f, AnnounceCredit);

    internal void AnnounceCredit()
    {
        // Without the [GPP] prefix the rest of the plugin's chat carries: the line says who it is from
        // already, and "[GPP] This match provided by Gamah Pug Plugin" says it twice.
        Server.PrintToChatAll($" This match provided by {Colorize("{green}")}Gamah Pug Plugin{Colorize("{default}")}");
        Server.PrintToChatAll($" {Colorize("{grey}")}https://github.com/Gamah/gamah-pug-plugin{Colorize("{default}")}");
    }

    // True when the round that just ended is the one the engine swaps sides on - the half, and every
    // overtime half. [SOURCE: a third-party pug plugin, MatchZy 0.9.1 Utility.cs IsTeamSwapRequired,
    //  itself from Get5, read 2026-10-19]
    private static bool IsSideSwapRound()
    {
        var rules = GameRules();
        if (rules == null) return false;

        return MatchRules.IsSideSwapRound(
            rules.TotalRoundsPlayed,
            ConVar.Find("mp_maxrounds")?.GetPrimitiveValue<int>() ?? 24,
            ConVar.Find("mp_overtime_maxrounds")?.GetPrimitiveValue<int>() ?? 6,
            ConVar.Find("mp_halftime")?.GetPrimitiveValue<bool>() ?? false);
    }

    // --- ending -----------------------------------------------------------------------------------

    // The engine's match end. Scores are read before anything restarts, the demo is given the GOTV flush
    // time it needs, and the server is handed back to an idle warmup.
    private void FinishMatch()
    {
        if (_matchPhase is MatchPhase.None or MatchPhase.Over) return;
        _matchPhase = MatchPhase.Over;

        var (score1, score2) = Score();
        string winner = score1 > score2 ? _team1Name : score2 > score1 ? _team2Name : "";
        Announce(winner.Length > 0
            ? $"{Colorize("{green}")}{winner}{Colorize("{default}")} win it {Math.Max(score1, score2)}-{Math.Min(score1, score2)}."
            : $"Drawn {score1}-{score2}.");

        // GOTV is still sending the last round when the match ends, and the map restart cuts it off
        // mid-flush, so mp_match_restart_delay is stretched to cover the broadcast delay and the demo is
        // stopped inside that window.
        // [SOURCE: a third-party pug plugin, MatchZy 0.9.1 Utility.cs HandleMatchEnd, read 2026-10-19]
        //
        // Only when there is a broadcast to flush. With GOTV off this was stretching the intermission
        // from 12s to 15s for nothing, and the intermission is time nobody can do anything in.
        int flush = TvDelaySeconds() + 15;
        if (TvDelaySeconds() > 0)
        {
            int needed = flush + 10;
            var restartDelay = ConVar.Find("mp_match_restart_delay");
            if (restartDelay != null && restartDelay.GetPrimitiveValue<int>() < needed)
            {
                Logger.LogInformation("Extending mp_match_restart_delay to {Needed}s so GOTV can finish.", needed);
                restartDelay.SetValue(needed);
            }
        }
        StopDemo(Math.Max(0, flush - 1));
        RecordMatchEnd(score1, score2, winner);

        ReturnDiscordTeams();
        StopMatchHud();

        _matchPhase = MatchPhase.None;
        _knifeSide = CsTeam.None;
        ResetPauses();

        ReturnToHeldWarmup();
    }

    // The MVP anthem that plays on into the second half, not fixed but prevented: the award for the round
    // that ends a half is simply never made, so there is no music to outlive the halftime.
    //
    // sv_nomvp is the only lever the engine has here - nothing addresses the anthem on its own, and
    // snd_musicvolume is a client archive cvar the server cannot touch. It costs that round's MVP: one
    // per half, not recorded in the stats, because the award is what is turned off rather than the sound.
    // That trade is the config key.
    //
    // Asked a round early, at the round start, because the award is handed out as the round ends. It is
    // written on every round rather than once, so a 1 left behind by a reload or an abandoned match is
    // cleared by the next ordinary round.
    private void SilenceTheHalftimeAnthem()
    {
        if (!Config.Match.SilenceHalftimeMvp) return;

        var rules = GameRules();
        if (rules == null) return;

        bool endsAHalf = MatchRules.RoundEndsAHalf(
            rules.TotalRoundsPlayed,
            ConVar.Find("mp_maxrounds")?.GetPrimitiveValue<int>() ?? 24,
            ConVar.Find("mp_overtime_maxrounds")?.GetPrimitiveValue<int>() ?? 6,
            ConVar.Find("mp_halftime")?.GetPrimitiveValue<bool>() ?? false);

        Server.ExecuteCommand($"sv_nomvp {(endsAHalf ? 1 : 0)}");
        if (endsAHalf)
        {
            Logger.LogInformation("Round {Round} ends a half - no MVP award for it, so no anthem to play "
                + "on into the next one.", rules.TotalRoundsPlayed + 1);
        }
    }

    // How long halftime actually lasted, which is the only number that settles whether an MVP anthem is
    // outliving it. mp_halftime_duration is a target the engine shortens when team intros are active, and
    // nothing announces the figure it settled on - so it is measured.
    //
    // GamePhase 4 is halftime. The watch starts at the round end that swaps the sides, waits for the
    // phase to arrive and logs how long it took to leave again.
    private void TimeTheHalftime()
    {
        var started = DateTime.UtcNow;
        bool arrived = false;
        int ticks = 0;
        CounterStrikeSharp.API.Modules.Timers.Timer? timer = null;
        timer = AddTimer(0.5f, () =>
        {
            bool atHalftime = GameRules()?.GamePhase == 4;
            if (atHalftime && !arrived)
            {
                arrived = true;
                started = DateTime.UtcNow;
            }

            // A minute is far longer than any halftime, so this is the "it never arrived" exit as well.
            if (++ticks > 120 || (arrived && !atHalftime))
            {
                timer?.Kill();
                Logger.LogInformation(arrived
                    ? $"Halftime lasted {(DateTime.UtcNow - started).TotalSeconds:F1}s "
                        + $"(mp_halftime_duration {ConVar.Find("mp_halftime_duration")?.GetPrimitiveValue<float>()}, "
                        + $"mp_min_halftime_duration {ConVar.Find("mp_min_halftime_duration")?.GetPrimitiveValue<float>()}, "
                        + $"mp_team_intro_type {ConVar.Find("mp_team_intro_type")?.StringValue}). "
                        + "An MVP anthem that is longer than this plays on into the second half."
                    : "Halftime never showed as GamePhase 4 - the side swap happened without one.");
            }
        }, TimerFlags.REPEAT);
    }

    // Ten seconds of what the server actually looks like after a called match: the game phase, and
    // whether anybody's pawn is being held still. Both of those have been the answer tonight - the
    // intermission freeze reads as a pawn nobody can move, and the two movetype fields disagree when
    // something has frozen a player and not let go.
    private void LogTheWarmupWeOpened()
    {
        int ticks = 0;
        CounterStrikeSharp.API.Modules.Timers.Timer? timer = null;
        timer = AddTimer(2.0f, () =>
        {
            if (++ticks > 30 || MatchRunning)
            {
                timer?.Kill();
                return;
            }
            try
            {
                var rules = GameRules();
                string movement = string.Join(", ", HumanPlayers().Where(player => !player.IsBot)
                    .Select(player =>
                    {
                        var pawn = player.PlayerPawn.Value;
                        // The team is in here because "stuck in spectator" turned out to be two different
                        // things wearing the same face: a corpse on a team, and an actual move to
                        // spectator by something that is not this plugin.
                        return pawn == null || !pawn.IsValid
                            ? $"{player.PlayerName}: {player.Team}, no pawn"
                            : $"{player.PlayerName}: {player.Team}, {pawn.MoveType}/{pawn.ActualMoveType} "
                                + $"hp {pawn.Health}";
                    }));
                Logger.LogInformation("Warmup +{Ticks}x2s: phase {Phase}, warmup {Warmup}, freeze {Freeze}, "
                    + "clinch {Clinch}, freezetime {FreezeTime}. {Movement}",
                    ticks, rules?.GamePhase, rules?.WarmupPeriod, rules?.FreezePeriod,
                    ConVar.Find("mp_match_can_clinch")?.GetPrimitiveValue<bool>(),
                    ConVar.Find("mp_freezetime")?.GetPrimitiveValue<int>(), movement);
            }
            catch (Exception error)
            {
                Logger.LogWarning("Could not read the warmup state: {Error}", error.Message);
            }
        }, TimerFlags.REPEAT);
    }

    // The hand-back !pug stop has always used, and the only ordering of it that works: the restart
    // first, the warmup cfg after. The other way round - warmup opened, restart behind it - opens the
    // warmup inside the round-end freeze, and a warmup whose clock is paused never counts that freeze
    // down. The room was left able to take about a step before being snapped back to where it stood.
    private void ReturnServerToWarmup()
    {
        Server.ExecuteCommand("mp_unpause_match;mp_match_end_restart false;mp_restartgame 1");
        ExecWarmupCfg();
        _respawnTheDeadNextRound = true;
    }

    // Warmup respawns the people who die in it. It does not respawn the people who were already dead when
    // it opened: whoever was alive when the match was called stays alive and whoever was not stays a
    // corpse, locked by mp_forcecamera to a team-mate's camera until the next map. That is the whole of
    // "stuck in spectator after a match" - it is not spectator, and a reconnect clears it because a
    // reconnect is a fresh spawn.
    //
    // mp_restartgame does not cover it either: it tops the living back up to full health and resurrects
    // nobody. And it is not the mp_respawn_on_death cvars - this server runs the warmup with both at 0
    // and people respawn in it regardless, so warmup respawn does not read them.
    //
    // So the one gap is the transition, and it is closed once rather than watched for: the hand-back
    // arms this, and the round start that the restart itself produces fires it. Which is the same thing
    // the ready phase's sweep does at its own transition, for the same reason.
    private bool _respawnTheDeadNextRound;

    // Set by the hand-back: the housekeeping sweep owed to a match that ended by itself, which has to
    // wait for the respawn pass below to finish reading the drafted rosters.
    private bool _housekeepAfterRespawn;

    private void RespawnWhoeverTheMatchLeftDead()
    {
        _respawnTheDeadNextRound = false;

        foreach (var player in HumanPlayers())
        {
            // A drafted player who is off the sides altogether goes back on their own one. Being dead on
            // a team and being moved off it look identical from the inside - both are somebody else's
            // camera - and only one of them is fixed by a respawn, so both are handled here. The side is
            // read live, because the halftime swap moved it.
            ulong id = Id(player);
            if (player.Team is not (CsTeam.CounterTerrorist or CsTeam.Terrorist))
            {
                if (!_team1.Contains(id) && !_team2.Contains(id)) continue;
                var side = _team1.Contains(id) ? _team1Side : SideOf(2);
                player.ChangeTeam(side);
                Logger.LogInformation("Put {Name} back on {Side} after the match - they came out of it "
                    + "off the sides.", player.PlayerName, side == CsTeam.CounterTerrorist ? "CT" : "T");
            }
            else if (player.PawnIsAlive)
            {
                continue;
            }

            // A team change hands no pawn back in the same frame, so the respawn waits for one.
            Server.NextFrame(() =>
            {
                if (!player.IsValid || player.PawnIsAlive) return;
                try
                {
                    player.Respawn();
                    Logger.LogInformation("Respawned {Name} into the warmup after the match.",
                        player.PlayerName);
                }
                catch (Exception error)
                {
                    Logger.LogWarning("Could not respawn {Name} into the warmup: {Error}",
                        player.PlayerName, error.Message);
                }
            });
        }

        HousekeepAfterMatch();
    }

    // The same sweep `!pug stop` runs, owed to every match that ends by itself: a finished pug leaves
    // behind the armbands, the volunteer pool, the pinned team size and whatever HUD was up, and the next
    // pug inherits all of it. Deferred to a frame after the respawns above so a sweep cannot land between
    // a team change and the respawn that follows it.
    private void HousekeepAfterMatch()
    {
        if (!_housekeepAfterRespawn) return;
        _housekeepAfterRespawn = false;

        Server.NextFrame(() =>
        {
            // A new pug got going while the intermission ran: it owns this state now.
            if (MatchRunning || _phase != PugPhase.Idle) return;

            SweepPugState();
            Logger.LogInformation("Post-match housekeeping done - armbands, phases and HUDs cleared.");
        });
    }

    // The engine ended the match itself: its end-of-match screen is up and GamePhase is 5 for
    // mp_match_restart_delay. Nothing may be sent in that window - that single rule is what all of
    // 2026-10-23 was about. A warmup exec'd one tick in aborted the end-of-match state and left the room
    // on a "match cancelled" 0-0 panel; mp_restartgame did not clear it; writing m_gamePhase back did
    // not either, and made our own check lie about it.
    //
    // Left alone, the engine clears it by itself: the intermission times out, the engine restarts and
    // everybody is in the warmup that was already set up. That was proved by accident, by a plugin
    // reload that took GPP out of the match entirely - the end screen came and went and nobody was
    // stuck. So this waits for the phase to leave 5 and only then hands the server back, with the
    // result panel after it. The map reload is the last resort it always should have been.
    private void ReturnToHeldWarmup()
    {
        int capSeconds = (ConVar.Find("mp_match_restart_delay")?.GetPrimitiveValue<int>() ?? 12)
            + Math.Max(1, Config.Match.PostMatchSeconds) + 10;
        int waited = 0;
        CounterStrikeSharp.API.Modules.Timers.Timer? timer = null;

        void HandBack(bool forced)
        {
            timer?.Kill();
            if (forced)
            {
                Logger.LogWarning("The end-of-match panel has not let go after {Seconds}s - reloading the "
                    + "map, which is the only other thing that clears it.", waited);
                ReloadThisMap();
                // The reload spawns everybody itself, so nothing is waiting on the drafted rosters.
                SweepPugState();
                Logger.LogInformation("Post-match housekeeping done - armbands, phases and HUDs cleared.");
                return;
            }
            Logger.LogInformation("Intermission over after {Seconds}s - warmup back, no map reload.", waited);
            ReturnServerToWarmup();
            LogTheWarmupWeOpened();

            // Not here: the sweep clears _team1/_team2, and the respawn pass armed by the hand-back needs
            // them one round start later to put a drafted player back on their own side. So it goes last,
            // after that pass has run.
            _housekeepAfterRespawn = true;

            // And a backstop, because the sweep is owed whether or not that round start ever arrives:
            // leaving the armbands set is how this bug hid in the first place.
            AddTimer(20.0f, HousekeepAfterMatch);
        }

        if (!InPostGame())
        {
            HandBack(forced: false);
            return;
        }

        timer = AddTimer(1.0f, () =>
        {
            // A new pug got going in the meantime: it owns the server now.
            if (MatchRunning || _phase != PugPhase.Idle)
            {
                timer?.Kill();
                return;
            }
            waited++;
            if (!InPostGame()) HandBack(forced: false);
            else if (waited >= capSeconds) HandBack(forced: true);
        }, TimerFlags.REPEAT);
    }

    // An admin ending a match that is still going: .endmatch, !pug stop. The engine is told to stop
    // scoring and the server is put back in a held warmup, because nothing else will.
    internal void AbandonMatch(string why)
    {
        bool wasRunning = MatchRunning;
        if (wasRunning && _matchPhase == MatchPhase.Live)
        {
            var (score1, score2) = Score();
            RecordMatchEnd(score1, score2, "");
            StopDemo(0);
        }

        _matchPhase = MatchPhase.None;
        _knifeSide = CsTeam.None;
        ResetPauses();
        StopReadyPhase();
        StopReadyHud();
        StopMatchHud();
        ReturnDiscordTeams();

        ReturnServerToWarmup();

        // Same housekeeping as a match that ends by itself, and on the same delay: the respawn pass still
        // has to read the rosters first. `!pug stop` has already swept by the time it gets here, and a
        // second sweep costs nothing.
        _housekeepAfterRespawn = true;
        AddTimer(20.0f, HousekeepAfterMatch);

        if (wasRunning) Announce($"Match ended. {why}");
    }

    // --- reading the match ------------------------------------------------------------------------

    internal static CCSGameRules? GameRules()
    {
        var proxy = Utilities.FindAllEntitiesByDesignerName<CCSGameRulesProxy>("cs_gamerules").FirstOrDefault();
        return proxy?.GameRules;
    }

    // Scores come off the team entities, which hold them per side, so they have to be read through
    // whichever side each drafted team is on at the time.
    private (int team1, int team2) Score()
    {
        int ct = 0;
        int t = 0;
        foreach (var team in Utilities.FindAllEntitiesByDesignerName<CCSTeam>("cs_team_manager"))
        {
            if (team.Teamname == "CT") ct = team.Score;
            else if (team.Teamname == "TERRORIST") t = team.Score;
        }
        return _team1Side == CsTeam.CounterTerrorist ? (ct, t) : (t, ct);
    }

    // GOTV's broadcast delay, which is how long after a round the viewers are still being sent it.
    private static int TvDelaySeconds()
    {
        if (!(ConVar.Find("tv_enable")?.GetPrimitiveValue<bool>() ?? false)) return 0;
        int delay = ConVar.Find("tv_delay")?.GetPrimitiveValue<int>() ?? 0;
        if (!(ConVar.Find("tv_enable1")?.GetPrimitiveValue<bool>() ?? false)) return delay;
        return Math.Max(delay, ConVar.Find("tv_delay1")?.GetPrimitiveValue<int>() ?? 0);
    }

    // 4 is halftime, 5 is the post-game panel. A pause is refused in both: the engine is already holding
    // the game and unpausing afterwards does not come back.
    // [SOURCE: a third-party pug plugin, MatchZy 0.9.1 Utility.cs IsHalfTimePhase/IsPostGamePhase,
    //  read 2026-10-19]
    private static bool InHalftime() => GameRules()?.GamePhase == 4;

    private static bool InPostGame() => GameRules()?.GamePhase == 5;

    // The drafted team on a side, by name. Falls back to the side's own name for anyone who walked in.
    // The side itself, not whoever is standing on it. SideName answers with a team name, which on the
    // side-choice panel read as "they are on team_Blackwolf right now" where it meant CT.
    private static string Side(CsTeam side) => side switch
    {
        CsTeam.CounterTerrorist => "CT",
        CsTeam.Terrorist => "T",
        _ => "nobody",
    };

    private string SideName(CsTeam side)
    {
        if (side == CsTeam.None) return "nobody";
        return side == _team1Side ? _team1Name : _team2Name;
    }

    private CsTeam SideOf(int teamNumber) => teamNumber == 1 ? _team1Side
        : _team1Side == CsTeam.CounterTerrorist ? CsTeam.Terrorist : CsTeam.CounterTerrorist;

    internal string MatchStatus()
    {
        if (_matchPhase == MatchPhase.None) return "No match running.";
        var (score1, score2) = Score();
        string where = _matchPhase switch
        {
            MatchPhase.Ready => $"ready phase, {ReadyCount()}/{ReadyNeeded()} ready",
            MatchPhase.Knife => "knife round",
            MatchPhase.SideChoice => $"{SideName(_knifeSide)} picking a side",
            MatchPhase.Live when PauseHasLanded => $"live, paused ({score1}-{score2})",
            MatchPhase.Live when _paused => $"live, pause called for the end of the round ({score1}-{score2})",
            MatchPhase.Live => $"live {score1}-{score2}",
            _ => "finishing up",
        };
        return $"{_team1Name} vs {_team2Name} on {_matchMap}: {where}.";
    }

    // Returns false and says why when a vote or a draft should not start. force ends whatever is running.
    private bool MatchIsClear(bool force, out bool waitForEnd)
    {
        waitForEnd = false;
        bool enginePlaying = !InWarmup();

        if (!MatchRunning && !enginePlaying) return true;

        if (!force)
        {
            Announce(MatchRunning
                ? $"A match is running ({MatchStatus()}) - !pug stop it, or use force."
                : "A match looks to be in progress - !pug stop it, or use force to start anyway.");
            return false;
        }

        Announce("Ending the match in progress first.");
        AbandonMatch("An admin started a new pug.");
        waitForEnd = true;
        return true;
    }

    // True when the server looks idle enough to run a draft: warmup, or a map that has not started yet.
    private static bool InWarmup()
    {
        var rules = GameRules();
        if (rules == null) return true; // map just loaded, nothing running
        return rules.WarmupPeriod || rules.TotalRoundsPlayed == 0;
    }

    // Strictly the engine's warmup flag: InWarmup() also counts a map with no rounds played, which
    // includes the knife round, and nothing that moves players may touch that.
    private static bool InWarmupPeriod() => GameRules()?.WarmupPeriod ?? false;
}
