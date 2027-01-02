"""Chart data for matplotlib figures (ADR-20270102090000 §3).

The driver loads this into each Python kernel. A displayed figure then comes
with its data, as MIME, beside the PNG, so a client can draw it again:

  {"type": "line"|"scatter"|"bar"|"pie"|"box_and_whisker", "title": ...,
   "x_label": ..., "y_label": ..., "elements": [...], ...}

Several plots in one figure are a {"type": "superchart", "elements": [charts]}.
A figure that holds none of these, or more than MAX_POINTS values, has no chart
data. Nothing here may fail or change the user's own display of the figure.
"""

from __future__ import annotations

import math
import re
from typing import Any, Dict, List, Optional, Sequence, Tuple

MIME = "application/vnd.gregale.chart+json"
MAX_POINTS = 5_000
_UNIT = re.compile(r"\(([^()]+)\)\s*$")


class _TooLarge(Exception):
    pass


def _plain(value: Any) -> Any:
    """value as JSON takes it: NaN, infinity and masked values are null."""
    if value is None or isinstance(value, (str, bool)):
        return value
    try:
        number = float(value)
    except (TypeError, ValueError):
        return str(value)
    return number if math.isfinite(number) else None


def _unit(label: str) -> Optional[str]:
    """The unit of a label such as "Price (USD)"."""
    found = _UNIT.search(label)
    return found[1].strip() if found else None


class _Axis:
    """One axis of a plot: its label, ticks and how its values are written."""

    def __init__(self, axis: Any) -> None:
        from matplotlib.category import StrCategoryConverter
        from matplotlib.dates import num2date

        self._num2date = num2date
        self.label = axis.get_label().get_text()
        get = getattr(axis, "get_converter", None)
        converter = get() if get else getattr(axis, "converter", None)
        # matplotlib's and pandas' date converters have no class in common.
        kind = type(converter).__name__
        # pandas draws a regular time series as periods: counts of its
        # frequency, which it keeps on the axis or the plot.
        self.freq = None
        if kind == "PeriodConverter":
            self.freq = getattr(axis, "freq", None) or getattr(axis.axes, "freq", None)
            if self.freq is None:
                raise ValueError("periods without a frequency")
        self.dates = "Date" in kind or self.freq is not None
        self.scale = "datetime" if self.dates else "categorical" if isinstance(converter, StrCategoryConverter) else axis.get_scale()
        low, high = sorted(axis.get_view_interval())
        self.ticks = [float(f"{t:.12g}") for t in axis.get_majorticklocs() if low <= t <= high]
        self.names = [str(name) for name in axis.get_major_formatter().format_ticks(self.ticks)]
        # Names the code gave its positions, not numbers that matplotlib wrote.
        self.named = self.scale == "categorical" or type(axis.get_major_formatter()).__name__ in ("FixedFormatter", "FuncFormatter")

    def value(self, v: Any) -> Any:
        number = _plain(v)
        if number is None:
            return None
        if self.scale == "categorical":
            return self._named(number, 1e-6) or number
        if self.freq is not None:
            from pandas import Period

            return Period(ordinal=round(number), freq=self.freq).start_time.tz_localize("UTC").isoformat()
        return self._num2date(number).isoformat() if self.dates else number

    def _named(self, position: float, reach: float) -> Optional[str]:
        """The name of the tick nearest to position, at most reach away."""
        near = min(zip(self.ticks, self.names), key=lambda t: abs(t[0] - position), default=None)
        return near[1] if near and near[1] and abs(near[0] - position) <= reach else None

    def name_at(self, position: float) -> str:
        """The tick name at a position, or the position itself. Bars of one
        group stand beside their tick, less than half way to the next."""
        if self.named:
            gaps = [b - a for a, b in zip(sorted(self.ticks), sorted(self.ticks)[1:])]
            name = self._named(position, 0.499 * min(gaps, default=1.0))
            if name:
                return name
        value = self.value(position)
        return value if isinstance(value, str) else f"{position:g}"

    def view(self, prefix: str) -> Dict[str, Any]:
        return {
            f"{prefix}_ticks": [self.value(t) for t in self.ticks],
            f"{prefix}_tick_labels": self.names,
            f"{prefix}_scale": self.scale,
        }


class _Plot:
    """The charts of one matplotlib Axes."""

    def __init__(self, ax: Any, left: int) -> None:
        self.ax, self.left = ax, left
        self.x, self.y = _Axis(ax.xaxis), _Axis(ax.yaxis)
        self.used: set = set()

    def _count(self, n: int) -> None:
        self.left -= n
        if self.left < 0:
            raise _TooLarge()

    def _chart(self, kind: str, elements: List[Dict[str, Any]], **more: Any) -> Dict[str, Any]:
        out: Dict[str, Any] = {"type": kind, "title": self.ax.get_title() or None}
        if kind != "pie":
            out.update(x_label=self.x.label or None, y_label=self.y.label or None, x_unit=_unit(self.x.label), y_unit=_unit(self.y.label))
        return {**out, **more, "elements": elements}

    def charts(self) -> List[Dict[str, Any]]:
        found = (self._pie(), self._boxes(), self._bars(), self._points("scatter", self._scatters()), self._points("line", self._lines()))
        return [chart for chart in found if chart]

    def _pie(self) -> Optional[Dict[str, Any]]:
        from matplotlib.patches import Wedge

        wedges = [p for p in self.ax.patches if isinstance(p, Wedge)]
        self._count(len(wedges))
        elements = [
            {"label": _own_label(w), "angle": _plain(abs(w.theta2 - w.theta1)), "radius": _plain(w.r)}
            for w in wedges
        ]
        return self._chart("pie", elements) if elements else None

    def _boxes(self) -> Optional[Dict[str, Any]]:
        """Axes.bxp keeps no record of a box but its lines, always drawn in
        this order: whisker, whisker, cap, cap, median, then any mean and
        outliers."""
        lines = list(self.ax.lines)
        elements = []
        i = 0
        while i + 5 <= len(lines):
            box = _box(lines[i:i + 5])
            if box is None:
                i += 1
                continue
            vertical, stats, position = box
            if i and len(lines[i - 1].get_xdata()) == 5:
                self.used.add(lines[i - 1])  # The box itself, drawn as a line.
            self.used.update(lines[i:i + 5])
            i += 5
            if i < len(lines) and _is_mean_line(lines[i], lines[i - 1], vertical):
                self.used.add(lines[i])
                i += 1
            markers: List[Any] = []
            while i < len(lines) and len(markers) < 2 and lines[i].get_linestyle() in ("None", "none", "", " "):
                self._check(len(lines[i].get_xdata()))
                markers.append(lines[i])
                self.used.add(lines[i])
                i += 1
            # Outliers come last, after the mean if it is a marker too.
            outliers: List[Any] = []
            if markers:
                outliers = _numbers(markers[-1].get_ydata() if vertical else markers[-1].get_xdata())
                if len(markers) == 1 and _is_mean_marker(markers[0], outliers, stats):
                    outliers = []
            self._count(5 + len(outliers))
            names = self.x if vertical else self.y
            elements.append({"label": names.name_at(position), **stats, "outliers": outliers})
        return self._chart("box_and_whisker", elements) if elements else None

    def _bars(self) -> Optional[Dict[str, Any]]:
        from matplotlib.container import BarContainer

        elements = []
        for group in self.ax.containers:
            if not isinstance(group, BarContainer):
                continue
            self._count(len(group.patches))
            flat = getattr(group, "orientation", None) == "horizontal"
            names = self.y if flat else self.x
            for bar in group.patches:
                start, size = (bar.get_y(), bar.get_height()) if flat else (bar.get_x(), bar.get_width())
                elements.append({
                    "label": names.name_at(start + size / 2),
                    "group": _own_label(group),
                    "value": _plain(bar.get_width() if flat else bar.get_height()),
                })
            if group.errorbar is not None:
                self.used.update(group.errorbar.get_children())
        return self._chart("bar", elements) if elements else None

    def _points(self, kind: str, series: List[Tuple[str, Sequence[Any], Sequence[Any]]]) -> Optional[Dict[str, Any]]:
        elements = []
        for label, xs, ys in series:
            self._count(len(xs))
            elements.append({"label": label, "points": [[self.x.value(x), self.y.value(y)] for x, y in zip(xs, ys)]})
        if not elements:
            return None
        return self._chart(kind, elements, **self.x.view("x"), **self.y.view("y"))

    def _scatters(self) -> List[Tuple[str, Sequence[Any], Sequence[Any]]]:
        from matplotlib.collections import PathCollection

        out = []
        for points in self.ax.collections:
            if isinstance(points, PathCollection):
                offsets = points.get_offsets()
                self._check(len(offsets))
                out.append((_own_label(points), _numbers(offsets[:, 0]), _numbers(offsets[:, 1])))
        return out

    def _lines(self) -> List[Tuple[str, Sequence[Any], Sequence[Any]]]:
        from matplotlib.container import ErrorbarContainer

        names = {}
        for group in self.ax.containers:
            if isinstance(group, ErrorbarContainer):
                line, caps, _ = group.lines
                self.used.update(caps)
                names[line] = _own_label(group)
        out = []
        for line in self.ax.lines:
            # axhline and axvline run over the plot, not through its data.
            if line in self.used or line.get_transform() != self.ax.transData:
                continue
            xs, ys = line.get_xdata(orig=False), line.get_ydata(orig=False)
            self._check(len(xs))
            out.append((names.get(line) or _own_label(line), _numbers(xs), _numbers(ys)))
        return out

    def _check(self, n: int) -> None:
        if n > self.left:
            raise _TooLarge()


def _own_label(artist: Any) -> str:
    """The label the code gave, not one matplotlib made up (_child0)."""
    label = str(artist.get_label() or "")
    return "" if label.startswith("_") else label


def _numbers(values: Any) -> List[Any]:
    import numpy as np

    return [_plain(v) for v in np.ma.asarray(values).filled(np.nan).tolist()] if np.ma.isMaskedArray(values) else [_plain(v) for v in values]


def _box(lines: List[Any]) -> Optional[Tuple[bool, Dict[str, Any], float]]:
    """Whether these five lines are a box's whiskers, caps and median: as
    (vertical, its statistics, its position)."""
    if any(len(line.get_xdata()) != 2 for line in lines):
        return None  # Before its values are read: a line may have millions.
    xs = [_numbers(line.get_xdata()) for line in lines]
    ys = [_numbers(line.get_ydata()) for line in lines]
    if any(len(v) != 2 or None in v for v in xs + ys):
        return None
    for vertical, across, along in ((True, xs, ys), (False, ys, xs)):
        low, high, low_cap, high_cap, median = along
        position = across[0][0]
        if (
            across[0] == across[1] == [position, position]
            and low_cap == [low[1], low[1]]
            and high_cap == [high[1], high[1]]
            and median[0] == median[1]
            and low[1] <= low[0] <= median[0] <= high[0] <= high[1]
            and across[2] == across[3]
            and across[2][0] <= position <= across[2][1]
        ):
            stats = {"min": low[1], "first_quartile": low[0], "median": median[0], "third_quartile": high[0], "max": high[1]}
            return vertical, stats, position
    return None


def _is_mean_line(line: Any, median: Any, vertical: bool) -> bool:
    """A box's mean drawn as a line lies across the box, as its median does."""
    def across(one: Any) -> List[Any]:
        return _numbers(one.get_xdata() if vertical else one.get_ydata())

    return len(line.get_xdata()) == 2 and across(line) == across(median)


def _is_mean_marker(line: Any, values: List[Any], stats: Dict[str, Any]) -> bool:
    """Whether a box's only markers are its mean, drawn without outliers: one
    point, which has the mean's marker or lies where no outlier does."""
    from matplotlib import rcParams

    if len(values) != 1 or values[0] is None:
        return False
    mean, outlier = rcParams["boxplot.meanprops.marker"], rcParams["boxplot.flierprops.marker"]
    return stats["min"] <= values[0] <= stats["max"] or line.get_marker() == mean != outlier


def chart_of(figure: Any) -> Optional[Dict[str, Any]]:
    """The figure's chart data, or None."""
    charts: List[Dict[str, Any]] = []
    left = MAX_POINTS
    try:
        for ax in figure.axes:
            if getattr(ax, "name", "") not in ("rectilinear", "polar") or hasattr(ax, "_colorbar"):
                continue
            plot = _Plot(ax, left)
            charts += plot.charts()
            left = plot.left
    except Exception:  # noqa: BLE001 - chart data is an extra: the figure itself still shows
        return None
    if len(charts) > 1:
        title = figure.get_suptitle() if hasattr(figure, "get_suptitle") else ""
        return {"type": "superchart", "title": title or None, "elements": charts}
    return charts[0] if charts else None


def register(shell: Any) -> None:
    """Adds MIME to what the kernel sends for a figure. matplotlib is not
    imported until the user's code does. Its backend removes every printer
    registered for a figure when it starts, so this knows a figure itself."""
    from IPython.core.formatters import BaseFormatter
    from traitlets import ObjectName, Unicode

    class ChartFormatter(BaseFormatter):
        format_type = Unicode(MIME)
        print_method = ObjectName("_repr_gregale_chart_")
        _return_type = dict

        def __call__(self, obj: Any) -> Optional[Dict[str, Any]]:
            if any((t.__module__, t.__name__) == ("matplotlib.figure", "Figure") for t in type(obj).__mro__):
                return chart_of(obj)
            return None

    shell.display_formatter.formatters[MIME] = ChartFormatter(parent=shell.display_formatter)
