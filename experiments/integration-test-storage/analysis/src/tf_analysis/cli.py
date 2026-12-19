"""CLI entry point for tf-analysis."""

from __future__ import annotations

import argparse
from pathlib import Path

from tf_analysis.charts import generate_all_charts
from tf_analysis.loader import load_experiment
from tf_analysis.report import export_tables, generate_report
from tf_analysis.stats import analyze_experiment


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="tf-analysis",
        description="Statistical analysis, SVG/PNG chart generation, and reporting for TicketForge experiments.",
    )
    parser.add_argument(
        "--experiment-dir",
        type=Path,
        required=True,
        help="Path to raw experiment directory containing experiment-manifest.json",
    )
    parser.add_argument(
        "--out-dir",
        type=Path,
        required=True,
        help="Output directory for tables, charts, and report.md",
    )
    parser.add_argument(
        "--formats",
        nargs="+",
        default=["svg", "png"],
        choices=["svg", "png"],
        help="Chart output formats (default: svg png)",
    )
    parser.add_argument(
        "--verify-checksums",
        action="store_true",
        help="Verify SHA-256 checksums.txt for every run directory before analyzing",
    )
    args = parser.parse_args(argv)

    data = load_experiment(args.experiment_dir, verify_checksums=args.verify_checksums)
    if args.verify_checksums and data.checksum_failures:
        print(f"WARNING: {len(data.checksum_failures)} checksum failure(s) detected:")
        for msg in data.checksum_failures[:10]:
            print(f"  - {msg}")

    results = analyze_experiment(data)
    tables_dir = args.out_dir / "tables"
    charts_dir = args.out_dir / "charts"

    export_tables(results, tables_dir)
    chart_paths = generate_all_charts(data, results, charts_dir, formats=args.formats)
    report_path = generate_report(data, results, args.out_dir, chart_paths)

    print(
        f"Analyzed {len(data.runs_df)} runs "
        f"({len(results.warmup_runs)} warmup, {len(results.measured_runs)} measured)."
    )
    print(f"Tables: {tables_dir}")
    print(f"Charts: {charts_dir} ({len(chart_paths)} files)")
    print(f"Report: {report_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
