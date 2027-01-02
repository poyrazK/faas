"""Chart data of a matplotlib figure (ADR-20270102090000 §3), with E2B
Code Interpreter's names: Result.chart is the figure's type, titles and
values, beside its picture in Result.png."""

from __future__ import annotations

from dataclasses import dataclass, field
from enum import Enum
from typing import Any, Dict, List, Optional, Tuple, Union

MIME = "application/vnd.gregale.chart+json"


class ChartType(str, Enum):
    LINE = "line"
    SCATTER = "scatter"
    BAR = "bar"
    PIE = "pie"
    BOX_AND_WHISKER = "box_and_whisker"
    SUPERCHART = "superchart"
    #: A type this client does not know; the values are in to_dict().
    UNKNOWN = "unknown"


@dataclass
class PointData:
    """One line or one group of dots; a date is ISO 8601 text."""

    label: str
    points: List[Tuple[Union[str, float], Union[str, float]]]


@dataclass
class BarData:
    label: str
    group: str
    value: float


@dataclass
class PieData:
    label: str
    angle: float
    radius: float


@dataclass
class BoxAndWhiskerData:
    label: str
    min: float
    first_quartile: float
    median: float
    third_quartile: float
    max: float
    outliers: List[float] = field(default_factory=list)


class Chart:
    """A figure's chart. to_dict() is the data as the session sent it."""

    type: ChartType
    title: Optional[str]
    elements: List[Any]

    def __init__(self, data: Dict[str, Any]) -> None:
        self._data = data
        try:
            self.type = ChartType(data.get("type"))
        except ValueError:
            self.type = ChartType.UNKNOWN
        self.title = data.get("title")
        self.elements = [self._element(e) for e in data.get("elements") or []]

    def _element(self, e: Dict[str, Any]) -> Any:
        return e

    def to_dict(self) -> Dict[str, Any]:
        return self._data

    def __repr__(self) -> str:
        return f"{type(self).__name__}(title={self.title!r}, elements={len(self.elements)})"


class Chart2D(Chart):
    x_label: Optional[str]
    y_label: Optional[str]
    x_unit: Optional[str]
    y_unit: Optional[str]

    def __init__(self, data: Dict[str, Any]) -> None:
        super().__init__(data)
        self.x_label = data.get("x_label")
        self.y_label = data.get("y_label")
        self.x_unit = data.get("x_unit")
        self.y_unit = data.get("y_unit")


class PointChart(Chart2D):
    x_ticks: List[Union[str, float]]
    x_tick_labels: List[str]
    x_scale: str
    y_ticks: List[Union[str, float]]
    y_tick_labels: List[str]
    y_scale: str
    elements: List[PointData]

    def __init__(self, data: Dict[str, Any]) -> None:
        super().__init__(data)
        self.x_ticks = list(data.get("x_ticks") or [])
        self.x_tick_labels = list(data.get("x_tick_labels") or [])
        self.x_scale = data.get("x_scale") or "linear"
        self.y_ticks = list(data.get("y_ticks") or [])
        self.y_tick_labels = list(data.get("y_tick_labels") or [])
        self.y_scale = data.get("y_scale") or "linear"

    def _element(self, e: Dict[str, Any]) -> PointData:
        return PointData(e.get("label") or "", [(p[0], p[1]) for p in e.get("points") or []])


class LineChart(PointChart):
    pass


class ScatterChart(PointChart):
    pass


class BarChart(Chart2D):
    elements: List[BarData]

    def _element(self, e: Dict[str, Any]) -> BarData:
        return BarData(e.get("label") or "", e.get("group") or "", e["value"])


class PieChart(Chart):
    elements: List[PieData]

    def _element(self, e: Dict[str, Any]) -> PieData:
        return PieData(e.get("label") or "", e["angle"], e["radius"])


class BoxAndWhiskerChart(Chart2D):
    elements: List[BoxAndWhiskerData]

    def _element(self, e: Dict[str, Any]) -> BoxAndWhiskerData:
        return BoxAndWhiskerData(
            e.get("label") or "", e["min"], e["first_quartile"], e["median"], e["third_quartile"], e["max"], list(e.get("outliers") or [])
        )


class SuperChart(Chart):
    """A figure with several charts; elements are the charts."""

    elements: List[Chart]

    def _element(self, e: Dict[str, Any]) -> Chart:
        return chart_from(e)


_CLASSES = {
    "line": LineChart,
    "scatter": ScatterChart,
    "bar": BarChart,
    "pie": PieChart,
    "box_and_whisker": BoxAndWhiskerChart,
    "superchart": SuperChart,
}


def chart_from(data: Dict[str, Any]) -> Chart:
    return _CLASSES.get(data.get("type", ""), Chart)(data)
