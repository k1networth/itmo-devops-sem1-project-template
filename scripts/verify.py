import csv
import io
import json
import os
import subprocess
import tarfile
import uuid
import zipfile
from decimal import Decimal
from urllib.error import HTTPError
from urllib.request import Request, urlopen

API = "http://127.0.0.1:8080/api/v0/prices"
COLUMNS = ["id", "name", "category", "price", "create_date"]


def export(query=""):
    with urlopen(API + query, timeout=30) as response:
        with zipfile.ZipFile(io.BytesIO(response.read())) as archive:
            assert archive.namelist() == ["data.csv"]
            with archive.open("data.csv") as member:
                reader = csv.DictReader(io.TextIOWrapper(member, encoding="utf-8", newline=""))
                assert reader.fieldnames == COLUMNS
                return list(reader)


def upload(csv_bytes, kind):
    data = io.BytesIO()
    if kind == "tar":
        with tarfile.open(fileobj=data, mode="w") as archive:
            member = tarfile.TarInfo("sample_data/data.csv")
            member.size = len(csv_bytes)
            archive.addfile(member, io.BytesIO(csv_bytes))
        url = API + "?type=tar"
        content_type = "application/x-tar"
    else:
        with zipfile.ZipFile(data, "w", zipfile.ZIP_DEFLATED) as archive:
            archive.writestr("sample_data/data.csv", csv_bytes)
        url = API
        content_type = "application/zip"
    request = Request(url, data=data.getvalue(), headers={"Content-Type": content_type})
    with urlopen(request, timeout=30) as response:
        return json.loads(response.read(), parse_float=Decimal)


def verify(category):
    before = export()
    total = sum(Decimal(row["price"]) for row in before) + Decimal("600.50")
    categories = len({row["category"] for row in before}) + 1
    csv_file = io.StringIO(newline="")
    writer = csv.writer(csv_file)
    writer.writerow(COLUMNS)
    writer.writerows([
        (101, "A", category, "100", "2040-01-01"),
        (102, "B", category, "200.50", "2040-01-02"),
        (103, "C", category, "300", "2040-01-03"),
        (104, "A", category, "100.00", "2040-01-01"),
        (105, "", category, "5", "2040-01-01"),
        (106, "bad date", category, "5", "2040-02-30"),
        (107, "bad price", category, "oops", "2040-01-01"),
    ])
    data = csv_file.getvalue().encode()
    expected = dict(total_count=7, duplicates_count=1, total_items=3,
                    total_categories=categories, total_price=total)
    for kind in ("tar", "zip"):
        actual = upload(data, kind)
        assert actual == expected, (kind, actual, expected)
        expected.update(duplicates_count=4, total_items=0)

    cases = {
        "": ["A", "B", "C"],
        "start=2040-01-02": ["B", "C"],
        "end=2040-01-02": ["A", "B"],
        "min=300": ["C"],
        "max=100": ["A"],
        "start=2040-01-01&end=2040-01-03&min=100&max=300": ["A", "B", "C"],
        "start=2040-01-02&end=2040-01-02&min=200&max=201": ["B"],
        "min=301": [],
    }
    for query, names in cases.items():
        actual = sorted(row["name"] for row in export("?" + query) if row["category"] == category)
        assert actual == names, (query, actual, names)

    for query in ("min=0", "max=2.5", "start=2040-02-30", "min=5&max=4"):
        try:
            export("?" + query)
        except HTTPError as error:
            assert error.code == 400, (query, error.code)
        else:
            raise AssertionError(f"Invalid filter accepted: {query}")


if __name__ == "__main__":
    category = "itmo-ci-" + uuid.uuid4().hex
    try:
        verify(category)
    finally:
        subprocess.run(
            ["psql", "-X", "-h", "127.0.0.1", "-U", "validator", "-d", "project-sem-1",
             "-v", "ON_ERROR_STOP=1", "-v", f"category={category}", "-f", "-"],
            input="DELETE FROM prices WHERE category = :'category';\n",
            text=True, check=True, env={**os.environ, "PGPASSWORD": "val1dat0r"},
        )
    print("OK: TAR, default ZIP, validation, exact totals, repeated import and inclusive filters")
