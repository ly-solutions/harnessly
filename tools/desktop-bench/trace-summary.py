"""Summarize renderer CPU time during the measured desktop interactions."""
import json
import statistics
import sys
from pathlib import Path


WORK = {
    "script": {"EvaluateScript", "FunctionCall", "RunMicrotasks", "TimerFire"},
    "style": {"UpdateLayoutTree", "RecalculateStyles"},
    "layout": {"Layout"},
    "paint": {"Paint", "PrePaint"},
}
TASKS = {"RunTask", "ThreadControllerImpl::RunTask"}
PANE_DURATION_US = 240_000  # SIDE_MOTION_MS in the production pane.
LONG_TASK_US = 16_000


def union_duration(intervals):
    total = 0
    end = 0
    for start, stop in sorted(intervals):
        total += max(0, stop - max(start, end))
        end = max(end, stop)
    return total


def phase(trace, name):
    marker = next(event for event in trace if event.get("name") == f"harnessly-{name}-start")
    thread = (marker["pid"], marker["tid"])
    events = [
        event
        for event in trace
        if (event.get("pid"), event.get("tid")) == thread
    ]
    stop = next(event["ts"] for event in events if event["name"] == f"harnessly-{name}-end")
    windows = [(marker["ts"], stop)]
    if name == "pane":
        toggles = [
            event["ts"]
            for event in events
            if event["name"] == "harnessly-pane-toggle" and marker["ts"] <= event["ts"] < stop
        ]
        if not toggles:
            # Older traces mark the same synthetic tool-button click via Blink.
            toggles = [
                event["ts"]
                for event in events
                if event["name"] == "EventDispatch" and marker["ts"] <= event["ts"] < stop
                and event.get("args", {}).get("data", {}).get("type") == "click"
            ]
        if not toggles:
            raise ValueError("No panel transitions in the trace")
        windows = [(start, min(stop, start + PANE_DURATION_US)) for start in toggles]

    def in_motion(event):
        return any(event["ts"] < end and start < event["ts"] + event["dur"] for start, end in windows)

    cpu = [event for event in events if event.get("ph") == "X" and "tdur" in event]
    frames = [
        event for event in cpu if event["name"] == "ProxyMain::BeginMainFrame" and in_motion(event)
    ]
    if not frames:
        raise ValueError(f"No renderer CPU frames for {name}")

    category_intervals = {
        category: [(event["tts"], event["tts"] + event["tdur"]) for event in cpu if event["name"] in names]
        for category, names in WORK.items()
    }

    def work_in_frame(frame, category):
        start = frame["tts"]
        end = start + frame["tdur"]
        return union_duration(
            (max(start, low), min(end, high))
            for low, high in category_intervals[category]
            if low < end and start < high
        )

    long_tasks = [
        event for event in cpu
        if event["name"] in TASKS and event["tdur"] > LONG_TASK_US and in_motion(event)
    ]
    times = sorted(frame["tdur"] for frame in frames)
    return {
        "frames": len(times),
        "motionWindows": len(windows),
        "medianCpuMs": round(statistics.median(times) / 1000, 2),
        "p95CpuMs": round(times[int((len(times) - 1) * 0.95)] / 1000, 2),
        "framesOver16Ms": sum(time > LONG_TASK_US for time in times),
        "longTasks": len(long_tasks),
        "maxTaskCpuMs": round(max((event["tdur"] for event in long_tasks), default=0) / 1000, 2),
        "meanWorkMs": {
            name: round(statistics.mean(work_in_frame(frame, name) for frame in frames) / 1000, 2)
            for name in WORK
        },
    }


trace = json.loads(Path(sys.argv[1]).read_bytes())["traceEvents"]
print(json.dumps({name: phase(trace, name) for name in sys.argv[2:] or ("pane", "drag")}))
