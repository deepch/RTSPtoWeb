import tempfile
import threading
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import archive


class ArchiveTest(unittest.TestCase):
    def test_retention_and_end(self):
        manifest = "".join(
            f"#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:0{i}Z\n"
            f"#EXTINF:1.0,\nseg/{i}.m4s\n" for i in range(4)
        ) + "#EXT-X-ENDLIST\n"
        with tempfile.TemporaryDirectory() as root:
            args = SimpleNamespace(root=Path(root), port=8083, keep=2, seconds=0)
            folder = args.root / "gate/0"
            folder.mkdir(parents=True)
            other = folder / "keep.mp4"
            other.touch()
            with patch("archive.time.time_ns", return_value=0), patch(
                "archive.fetch", side_effect=lambda port, base, name:
                manifest.encode() if name == "index.m3u8" else name.encode()
            ):
                archive.record(args, "gate/0", threading.Event())
            self.assertTrue(other.exists())
            self.assertEqual([p.read_bytes() for _, _, p in archive.files(folder)],
                             [b"init.mp4seg/2.m4s", b"init.mp4seg/3.m4s"])

    def test_time_and_uri(self):
        with self.assertRaises(ValueError):
            archive.timestamp("2026-12-22T10:00:00")
        self.assertEqual(list(archive.segments(
            "#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:00Z\n"
            "#EXTINF:2,\nhttps://example.invalid/seg/0.m4s\n")), [])
