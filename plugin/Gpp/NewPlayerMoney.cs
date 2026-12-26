using CounterStrikeSharp.API;
using CounterStrikeSharp.API.Core;
using CounterStrikeSharp.API.Modules.Cvars;
using CounterStrikeSharp.API.Modules.Utils;
using Microsoft.Extensions.Logging;

namespace Gpp;

// Somebody new to a live match is raised to what a teammate has. Switches and reconnects are not touched:
// the engine keeps those players' money itself.
public partial class Gpp
{
    // The default pistol is in the engine's equipment value, and a new player is given one too.
    private const int DefaultPistolValue = 200;

    // Everyone who has spawned in this match, so leaving and coming back is never new again.
    private readonly HashSet<ulong> _hasPlayed = [];

    // What each player who had already played was worth when the round started, before anyone bought.
    private readonly List<(CsTeam Side, int Worth)> _roundStartWorth = [];

    private void HookNewPlayerMoney()
    {
        RegisterEventHandler<EventRoundStart>((_, _) =>
        {
            AfterTick(ReadRoundStartWorth);
            return HookResult.Continue;
        });

        // The round's own spawns come before its round start, so the money waits for that to be read.
        RegisterEventHandler<EventPlayerSpawn>((@event, _) =>
        {
            var player = @event.Userid;
            if (_matchPhase != MatchPhase.Live || player == null || !player.IsValid) return HookResult.Continue;

            ulong id = Id(player);
            if (id != 0 && !_hasPlayed.Contains(id)) AddTimer(0.1f, () => PayNewPlayer(id));
            return HookResult.Continue;
        });
    }

    private void ForgetNewPlayerMoney()
    {
        _hasPlayed.Clear();
        _roundStartWorth.Clear();
    }

    private void ReadRoundStartWorth()
    {
        _roundStartWorth.Clear();
        if (_matchPhase != MatchPhase.Live) return;

        foreach (var player in HumanPlayers())
        {
            if (player.Team is not (CsTeam.CounterTerrorist or CsTeam.Terrorist)) continue;
            if (!_hasPlayed.Contains(Id(player)) || player.InGameMoneyServices is not { } money) continue;

            int gear = player.PlayerPawn.Value is { IsValid: true } pawn ? pawn.RoundStartEquipmentValue : 0;
            _roundStartWorth.Add((player.Team, money.Account + Math.Max(0, gear - DefaultPistolValue)));
        }
    }

    private void PayNewPlayer(ulong id)
    {
        if (Retired || _matchPhase != MatchPhase.Live) return;
        var player = PlayerBySteamId(id);
        // Freeze time only. Joining mid-round can fire a spawn too, and money given then would have the
        // round award paid on top of it: that player is still new at the next round's spawn.
        if (!(GameRules()?.FreezePeriod ?? false)) return;
        if (player == null || !HasLiveBody(player)) return;
        if (player.Team is not (CsTeam.CounterTerrorist or CsTeam.Terrorist)) return;
        if (player.InGameMoneyServices is not { } money || !_hasPlayed.Add(id)) return;

        var side = _roundStartWorth.Where(p => p.Side == player.Team).ToList();
        int? target = MatchRules.NewPlayerMoney(
            (side.Count > 0 ? side : _roundStartWorth).Select(p => p.Worth),
            Config.NewPlayerMoneyStep,
            Math.Min(Config.NewPlayerMoneyMax, ConVar.Find("mp_maxmoney")?.GetPrimitiveValue<int>() ?? 16000));
        if (target is not { } amount || amount <= money.Account) return;

        int before = money.Account;
        money.Account = amount;
        Utilities.SetStateChanged(player, "CCSPlayerController", "m_pInGameMoneyServices");
        player.PrintToChat(Prefix() + $"You're new to this match, so you start on ${amount} to match your team.");
        Logger.LogInformation("{Name} is new to the match: ${Before} raised to ${After}.",
            player.PlayerName, before, amount);
    }
}
