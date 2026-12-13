import gzip

from blipwatch.record import HourlyWriter, hour_file

HOUR = 3600


def test_hour_file_uses_utc_hour(tmp_path):
    assert hour_file(tmp_path, 0).name == "ais-19700101T00.jsonl.gz"
    assert hour_file(tmp_path, HOUR + 5).name == "ais-19700101T01.jsonl.gz"


def test_writer_rotates_per_hour_and_appends(tmp_path):
    writer = HourlyWriter(tmp_path)
    writer.write("a", 10)
    writer.write("b", 20)
    writer.write("c", HOUR + 1)
    writer.close()
    again = HourlyWriter(tmp_path)  # a restart in the same hour must not overwrite
    again.write("d", HOUR + 2)
    again.close()
    read = {p.name: gzip.open(p, "rt").read().split() for p in tmp_path.iterdir()}
    assert read == {"ais-19700101T00.jsonl.gz": ["a", "b"], "ais-19700101T01.jsonl.gz": ["c", "d"]}
    assert writer.lines == 3
