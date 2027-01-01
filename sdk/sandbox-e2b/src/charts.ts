// Chart data of a matplotlib figure (ADR-20270102090000 §3), with E2B Code
// Interpreter's names: Result.chart is the figure's type, titles and values,
// beside its picture in Result.png.

export const CHART_MIME = 'application/vnd.gregale.chart+json';

export type ChartType = 'line' | 'scatter' | 'bar' | 'pie' | 'box_and_whisker' | 'superchart';

/** One line or one group of dots; a date is ISO 8601 text. */
export type PointData = { label: string; points: [number | string, number | string][] };
export type BarData = { label: string; group: string; value: number };
export type PieData = { label: string; angle: number; radius: number };
export type BoxAndWhiskerData = {
  label: string;
  min: number;
  first_quartile: number;
  median: number;
  third_quartile: number;
  max: number;
  outliers: number[];
};

type Axes = { x_label: string | null; y_label: string | null; x_unit: string | null; y_unit: string | null };
type Ticks = {
  x_ticks: (number | string)[];
  x_tick_labels: string[];
  x_scale: string;
  y_ticks: (number | string)[];
  y_tick_labels: string[];
  y_scale: string;
};

export type LineChart = { type: 'line'; title: string | null; elements: PointData[] } & Axes & Ticks;
export type ScatterChart = { type: 'scatter'; title: string | null; elements: PointData[] } & Axes & Ticks;
export type BarChart = { type: 'bar'; title: string | null; elements: BarData[] } & Axes;
export type PieChart = { type: 'pie'; title: string | null; elements: PieData[] };
export type BoxAndWhiskerChart = { type: 'box_and_whisker'; title: string | null; elements: BoxAndWhiskerData[] } & Axes;
/** A figure with several charts; elements are the charts. */
export type SuperChart = { type: 'superchart'; title: string | null; elements: Chart[] };

export type Chart = LineChart | ScatterChart | BarChart | PieChart | BoxAndWhiskerChart | SuperChart;
