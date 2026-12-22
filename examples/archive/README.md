# Scheduled and rolling local recording

Use this optional Python 3.10+ example on a Unix host with a trusted, unauthenticated **loopback-only** RTSPtoWeb classic HLS endpoint. No camera credentials are required. Do not disable authorization on an exposed service. For token-protected installations use the [management recording API](../../doc/api.md) instead. Use a dedicated private directory on a filesystem supporting file locks and hard links.

```bash
# Record continuously, one independently playable MP4 per complete segment
python3 examples/archive/archive.py /srv/relay-clips gate/0 yard/1
# Or retain roughly the last hour as new segments arrive
python3 examples/archive/archive.py /srv/relay-clips gate/0 yard/1 --keep 3600
# Record for a fixed time window and exit
python3 examples/archive/archive.py /srv/relay-clips gate/0 --seconds 120
```

For a daily window from 08:00 to 09:00 in the scheduler's time zone, use a crontab entry such as

```cron
0 8 * * * /usr/bin/python3 /opt/RTSPtoWeb/examples/archive/archive.py /srv/relay-clips gate/0 yard/1 --seconds 3600
```

Filter by camera and time interval, then play the matching clips in sequence with mpv. The list includes clips that overlap the interval. Use a time zone or UTC.

```bash
python3 examples/archive/archive.py /srv/relay-clips gate/0 --list \
  --after 2026-12-22T08:10:00Z --before 2026-12-22T08:12:00Z > gate.m3u
mpv --playlist=gate.m3u
```

The relay supplies program dates, keyframe boundaries and fragmented MP4. Recording starts at the first available segment beginning at or after launch. A cold playlist takes several segments to start. Sub-segment windows can contain no clips. No re-encoding or partial segment cutting is performed. Keep the host clock synchronized. Up to 16 selected channels run concurrently. A second writer for the same channel fails. A failed request ends the job with an error. Monitor the exit status, disk space and gaps, and restart with a supervisor if appropriate.

**Retention deletes files.** Only use a directory managed by this example. With `--keep`, completed files named `clip-<start-ms>-<duration-ms>.mp4` under the selected channel are removed as newer segments arrive. Without it files accumulate. Stop recording before changing codecs. This is a local example without a hosted playback interface.
