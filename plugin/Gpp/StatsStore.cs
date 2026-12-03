using Microsoft.Data.Sqlite;

namespace Gpp;

// The stats database: the schema and the three statements that write it, with no CounterStrikeSharp in
// sight so that Gpp.Tests can run them against a real SQLite file. SQL typos and a missing parameter look
// exactly like working code until a pug ends.
internal static class StatsStore
{
    internal record PlayerRow(
        ulong SteamId,
        string Name,
        string Team,
        int Kills,
        int Deaths,
        int Assists,
        int Damage,
        int Headshots,
        int Mvps);

    // Opened per write: a pug server writes twice an hour, so there is nothing to gain from holding a
    // connection open, and a crashed plugin cannot leave a locked file behind.
    public static SqliteConnection Open(string path)
    {
        string? directory = Path.GetDirectoryName(path);
        if (!string.IsNullOrEmpty(directory)) Directory.CreateDirectory(directory);

        var connection = new SqliteConnection($"Data Source={path}");
        connection.Open();
        EnsureSchema(connection);
        return connection;
    }

    public static void EnsureSchema(SqliteConnection connection)
    {
        using var command = connection.CreateCommand();
        // WAL so a reader (a stats page, sqlite3 on the box) can read while a match is being written.
        command.CommandText = """
            PRAGMA journal_mode=WAL;
            CREATE TABLE IF NOT EXISTS gpp_matches (
                matchid    INTEGER PRIMARY KEY,
                map        TEXT    NOT NULL,
                team1      TEXT    NOT NULL,
                team2      TEXT    NOT NULL,
                score1     INTEGER NOT NULL DEFAULT 0,
                score2     INTEGER NOT NULL DEFAULT 0,
                winner     TEXT    NOT NULL DEFAULT '',
                started_at TEXT    NOT NULL,
                ended_at   TEXT,
                demo       TEXT
            );
            CREATE TABLE IF NOT EXISTS gpp_players (
                matchid   INTEGER NOT NULL,
                steamid64 INTEGER NOT NULL,
                name      TEXT    NOT NULL,
                team      TEXT    NOT NULL DEFAULT '',
                kills     INTEGER NOT NULL DEFAULT 0,
                deaths    INTEGER NOT NULL DEFAULT 0,
                assists   INTEGER NOT NULL DEFAULT 0,
                damage    INTEGER NOT NULL DEFAULT 0,
                headshots INTEGER NOT NULL DEFAULT 0,
                mvps      INTEGER NOT NULL DEFAULT 0,
                PRIMARY KEY (matchid, steamid64)
            );
            """;
        command.ExecuteNonQuery();

        // A database written before the demo column existed gets it added; CREATE TABLE IF NOT EXISTS
        // leaves an existing table alone.
        using var columns = connection.CreateCommand();
        columns.CommandText = "SELECT COUNT(*) FROM pragma_table_info('gpp_matches') WHERE name = 'demo'";
        if ((long)columns.ExecuteScalar()! == 0)
        {
            using var alter = connection.CreateCommand();
            alter.CommandText = "ALTER TABLE gpp_matches ADD COLUMN demo TEXT";
            alter.ExecuteNonQuery();
        }
    }

    // The demo's file name, without its directory, once the recording has been moved into demo_path. It is
    // what ties a demo to its match for the stats site and its demo parser.
    public static void SetDemo(SqliteConnection connection, long matchId, string fileName)
    {
        using var command = connection.CreateCommand();
        command.CommandText = "UPDATE gpp_matches SET demo = $demo WHERE matchid = $matchid";
        command.Parameters.AddWithValue("$demo", fileName);
        command.Parameters.AddWithValue("$matchid", matchId);
        command.ExecuteNonQuery();
    }

    // A read-only copy of the database for anything outside this process to read.
    //
    // The live file is WAL, and a WAL database cannot be opened *at all* - not even read-only - without
    // creating its "-shm" sidecar in the database's own directory. The stats site runs as its own user
    // with no write access there, so every page it served died on `SQLite Error 14: unable to open
    // database file` while the data behind it was perfectly fine. That is not a permission to grant: a
    // reader of match history has no business holding a write bit next to a live Gpp.dll.
    //
    // VACUUM INTO settles it instead of working around it. The output is a fresh, fully checkpointed
    // database in rollback-journal mode, and a reader opening a non-WAL file read-only needs no sidecar
    // and so no write access anywhere. The copy is taken on the writing connection, inside the same task
    // that just committed, so it is a consistent snapshot of a quiet moment rather than a race with the
    // next round.
    //
    // VACUUM INTO refuses an existing target, so the copy lands beside the destination and is moved over
    // it. The move is atomic within a filesystem, which is what stops the site reading a half-written
    // file.
    // [SOURCE: SQLite requires write access to create the -shm of a WAL database; measured on this server
    // 2026-11-07 as the cause of the stats site's 500s.]
    public static void Snapshot(SqliteConnection connection, string path)
    {
        string? directory = Path.GetDirectoryName(path);
        if (!string.IsNullOrEmpty(directory)) Directory.CreateDirectory(directory);

        string staging = path + ".tmp";
        File.Delete(staging);

        using var command = connection.CreateCommand();
        // No parameter binding: VACUUM INTO takes a literal, so the quote is doubled by hand.
        command.CommandText = $"VACUUM INTO '{path.Replace("'", "''")}.tmp'";
        command.ExecuteNonQuery();

        File.Move(staging, path, overwrite: true);
    }

    // Written when the match goes live, so a match that never finishes still leaves a row saying it ran.
    public static void StartMatch(SqliteConnection connection, long matchId, string map, string team1,
        string team2, DateTime startedAt)
    {
        using var command = connection.CreateCommand();
        command.CommandText = """
            INSERT OR REPLACE INTO gpp_matches
                (matchid, map, team1, team2, score1, score2, winner, started_at, ended_at)
            VALUES ($matchid, $map, $team1, $team2, 0, 0, '', $started, NULL)
            """;
        command.Parameters.AddWithValue("$matchid", matchId);
        command.Parameters.AddWithValue("$map", map);
        command.Parameters.AddWithValue("$team1", team1);
        command.Parameters.AddWithValue("$team2", team2);
        command.Parameters.AddWithValue("$started", Stamp(startedAt));
        command.ExecuteNonQuery();
    }

    // The scores, and every player who did something while the match was live, in one transaction: half a
    // scoreboard is worse than none.
    public static void EndMatch(SqliteConnection connection, long matchId, int score1, int score2,
        string winner, DateTime endedAt, IEnumerable<PlayerRow> players)
    {
        using var transaction = connection.BeginTransaction();

        using (var command = connection.CreateCommand())
        {
            command.CommandText = """
                UPDATE gpp_matches
                   SET score1 = $score1, score2 = $score2, winner = $winner, ended_at = $ended
                 WHERE matchid = $matchid
                """;
            command.Parameters.AddWithValue("$score1", score1);
            command.Parameters.AddWithValue("$score2", score2);
            command.Parameters.AddWithValue("$winner", winner);
            command.Parameters.AddWithValue("$ended", Stamp(endedAt));
            command.Parameters.AddWithValue("$matchid", matchId);
            command.ExecuteNonQuery();
        }

        foreach (var player in players)
        {
            using var command = connection.CreateCommand();
            command.CommandText = """
                INSERT OR REPLACE INTO gpp_players
                    (matchid, steamid64, name, team, kills, deaths, assists, damage, headshots, mvps)
                VALUES ($matchid, $steamid, $name, $team, $kills, $deaths, $assists, $damage, $headshots, $mvps)
                """;
            command.Parameters.AddWithValue("$matchid", matchId);
            // SQLite has no unsigned integer, and a SteamID64 does not fit a signed one as a number anyone
            // would read; it is stored as the same bit pattern and read back with the same cast.
            command.Parameters.AddWithValue("$steamid", unchecked((long)player.SteamId));
            command.Parameters.AddWithValue("$name", player.Name);
            command.Parameters.AddWithValue("$team", player.Team);
            command.Parameters.AddWithValue("$kills", player.Kills);
            command.Parameters.AddWithValue("$deaths", player.Deaths);
            command.Parameters.AddWithValue("$assists", player.Assists);
            command.Parameters.AddWithValue("$damage", player.Damage);
            command.Parameters.AddWithValue("$headshots", player.Headshots);
            command.Parameters.AddWithValue("$mvps", player.Mvps);
            command.ExecuteNonQuery();
        }

        transaction.Commit();
    }

    // Seconds precision, UTC, sortable as text - which is the only thing SQLite can do with it.
    private static string Stamp(DateTime when) => when.ToUniversalTime().ToString("s");
}
