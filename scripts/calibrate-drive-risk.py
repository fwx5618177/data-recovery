"""Offline fixed-horizon validation with Backblaze Drive Stats daily CSV files.
Source: https://www.backblaze.com/cloud-storage/resources/hard-drive-test-data
No serial numbers or individual observations are exported.
"""
import argparse
import csv
import datetime as dt
import hashlib
import io
import json
import math
from pathlib import Path
from zipfile import ZipFile

GROUPS = ("clear", "reallocated", "pending", "both")

def bounds(n, k):
    if not n:
        return None
    z = 1.95996398454
    p = k / n
    mid = p + z*z/(2*n)
    half = z*math.sqrt(p*(1-p)/n + z*z/(4*n*n))
    return [max(0, (mid-half)/(1+z*z/n)), min(1, (mid+half)/(1+z*z/n))]

def cohort(archive, start, holdout):
    members = {}
    for m in archive.infolist():
        if m.filename.startswith("__MACOSX/"):
            continue
        name = Path(m.filename).name
        if name.endswith(".csv"):
            if name in members:
                raise ValueError("Duplicate daily CSV")
            members[name] = m
    baseline, events, last = {}, {}, {}
    excluded = 0
    for i in range(31):
        date = str(start + dt.timedelta(days=i))
        entry = members[date+".csv"]
        if entry.file_size > 1 << 30:
            raise ValueError("Daily file too large")
        seen = set()
        with archive.open(entry) as raw:
            rows = csv.reader(io.TextIOWrapper(raw, encoding="utf-8-sig", newline=""))
            header = next(rows)
            di, si, mi, fi, ri, pi = [header.index(n) for n in
                ("date", "serial_number", "model", "failure", "smart_5_raw", "smart_197_raw")]
            for row in rows:
                if row[di] != date or row[fi] not in ("0", "1") or not row[si] or not row[mi]:
                    raise ValueError("Invalid daily observation")
                key = row[si]
                if key in seen:
                    raise ValueError("Duplicate device-day in "+date)
                seen.add(key)
                if i == 0:
                    # Disjoint serial-based split. Index-day failures are not predictions.
                    if bool(hashlib.sha256(key.encode()).digest()[0] & 1) != holdout:
                        continue
                    if row[fi] == "1" or not row[ri].isdigit() or not row[pi].isdigit():
                        excluded += 1
                        continue
                    group = GROUPS[int(int(row[ri]) > 0) + 2*int(int(row[pi]) > 0)]
                    baseline[key] = (row[mi], group)
                elif key in baseline and baseline[key][0] == row[mi]:
                    if row[fi] == "1":
                        events.setdefault(key, i)
                    last[key] = i
    counts = {k: dict(n=0, failures=0, censored=0) for k in GROUPS}
    for key, (_, group) in baseline.items():
        r = counts[group]
        if key not in events and last.get(key,0)!=30:
            r["censored"] += 1
            continue
        r["n"] += 1
        r["failures"] += int(key in events)
    # Risk set includes devices up to their last observed day. A recorded
    # event takes precedence over the last sighting on that day.
    for group, r in counts.items():
        end = [0]*31
        dead = [0]*31
        for key, (_, kind) in baseline.items():
            if kind != group:
                continue
            if key in events:
                dead[events[key]] += 1
            else:
                end[last.get(key,0)] += 1
        at_risk = sum(end)+sum(dead)-end[0]
        survival = 1.0
        curve = {}
        for day in range(1,31):
            if not at_risk:
                break
            survival *= 1-dead[day]/at_risk
            if day in (7,14,30):
                curve[str(day)] = {"riskSet":at_risk,"failureProbability":1-survival}
            at_risk -= dead[day]+end[day]
        r["kaplanMeier"] = curve
    n = sum(r["n"] for r in counts.values())
    f = sum(r["failures"] for r in counts.values())
    if not n:
        raise ValueError("No eligible follow-up")
    return dict(start=str(start), n=n, failures=f, excluded=excluded, groups=counts)

def evaluate(train, test):
    prior = train["failures"]/train["n"]
    score = null = expected = deviation = 0
    for g in GROUPS:
        a, b = train["groups"][g], test["groups"][g]
        prob = (a["failures"]+100*prior)/(a["n"]+100)
        a["probability"] = prob
        n, k = b["n"], b["failures"]
        b["observed"] = k/n if n else None
        b["wilson95"] = bounds(n,k)
        expected += prob*n
        deviation += abs(k-prob*n)
        score += k*(1-prob)**2+(n-k)*prob**2
        null += k*(1-prior)**2+(n-k)*prior**2
    return dict(brier=score/test["n"], baselineBrier=null/test["n"],
                skill=1-score/null if null else None,
                expectedFailures=expected, observedFailures=test["failures"],
                observedToExpected=test["failures"]/expected if expected else None,
                groupedCalibrationError=deviation/test["n"])

def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("archive",type=Path)
    p.add_argument("--test-archive",type=Path,help="Optional independent Drive Stats ZIP for the test dates")
    p.add_argument("--train",type=dt.date.fromisoformat,default=dt.date(2013,6,1))
    p.add_argument("--test",type=dt.date.fromisoformat,default=dt.date(2013,11,30))
    args = p.parse_args()
    if (args.test-args.train).days <= 30:
        p.error("Non-overlapping time windows required")
    with ZipFile(args.archive) as z:
        train = cohort(z,args.train,False)
    holdout = args.test_archive or args.archive
    with ZipFile(holdout) as z:
        test = cohort(z,args.test,True)
    metrics = evaluate(train,test)
    with args.archive.open("rb") as src:
        digest = hashlib.file_digest(src,"sha256").hexdigest()
    with holdout.open("rb") as src:
        test_digest = hashlib.file_digest(src,"sha256").hexdigest()
    print(json.dumps(dict(testArchiveSHA256=test_digest, schema="drive-stats-30d/v1", source="Backblaze Drive Stats",
        archiveSHA256=digest, horizonDays=30, train=train, test=test, metrics=metrics,
        scope="Historical cohorts only. No per-drive remaining life estimate."),indent=2))

if __name__ == "__main__":
    main()
