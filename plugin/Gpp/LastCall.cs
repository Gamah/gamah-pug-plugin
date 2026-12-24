using CounterStrikeSharp.API.Modules.Timers;

namespace Gpp;

// The map vote closed with fewer than two volunteers. The random picks go on screen and anybody can still
// !captain: a pick who does keeps the armband, and one who does not loses it to somebody who did.
public partial class Gpp
{
    private int _lastCallSecondsLeft;
    private CounterStrikeSharp.API.Modules.Timers.Timer? _lastCallTimer;
    private MapEntry? _lastCallMap;

    private void StartLastCall(MapEntry map, List<ulong> volunteers)
    {
        _volunteers.Clear();
        _volunteers.UnionWith(volunteers);
        _lastCallMap = map;
        _lastCallSecondsLeft = Config.CaptainLastCallSeconds;
        _phase = PugPhase.LastCall;
        StartHud();

        var random = new[] { _captain1, _captain2 }.Where(id => !_volunteers.Contains(id)).Select(Name);
        Prompt($"Random captain: {string.Join(" and ", random)}. {_lastCallSecondsLeft}s to sign up instead.",
            "!captain", Everybody);
        _lastCallTimer = AddTimer(1.0f, LastCallTick, TimerFlags.REPEAT);
    }

    private void LastCallTick()
    {
        FillLastCall();
        bool settled = _volunteers.Contains(_captain1) && _volunteers.Contains(_captain2);
        if (--_lastCallSecondsLeft > 0 && !settled) return;

        _lastCallTimer?.Kill();
        _lastCallTimer = null;
        AfterTick(FinishLastCall);
    }

    // A captain who left is replaced straight away, so the board never names somebody who is gone.
    private void FillLastCall()
    {
        var ids = HumanPlayers().Select(Id).ToList();
        if (!ids.Contains(_captain1)) _captain1 = DrawCaptain(ids, _captain2);
        if (!ids.Contains(_captain2)) _captain2 = DrawCaptain(ids, _captain1);
    }

    private void FinishLastCall()
    {
        if (_phase != PugPhase.LastCall || _lastCallMap == null) return;
        var map = _lastCallMap;

        FillLastCall();
        var standing = Standing();
        (_captain1, _captain2) = MatchRules.LastCallCaptains(_captain1, _captain2, standing, _rng.Next(2) == 0);

        // Signed up but not drawn: first in line if a captain does not make it to the new map.
        _spareVolunteers.Clear();
        _spareVolunteers.UnionWith(standing.Where(id => id != _captain1 && id != _captain2));

        ResetLastCall();
        _volunteers.Clear();
        StopHud();
        _phase = PugPhase.Idle;

        foreach (var player in HumanPlayers()) _names[Id(player)] = player.PlayerName;
        AnnounceCaptains("");
        LeaveForMap(map);
    }

    private void ResetLastCall()
    {
        _lastCallTimer?.Kill();
        _lastCallTimer = null;
        _lastCallSecondsLeft = 0;
        _lastCallMap = null;
    }
}
