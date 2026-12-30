import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Select } from "./Select";

describe("Select", () => {
  it("renders selected option label and updates on controlled selection", async () => {
    const onChange = vi.fn();
    function Harness() {
      const [val, setVal] = useState("medium");
      return (
        <Select
          aria-label="Priority"
          value={val}
          onChange={(e) => {
            onChange(e.target.value);
            setVal(e.target.value);
          }}
        >
          <option value="high">High</option>
          <option value="medium">Medium</option>
          <option value="low">Low</option>
        </Select>
      );
    }

    const user = userEvent.setup();
    render(<Harness />);

    const select = screen.getByLabelText("Priority");
    expect(select).toHaveValue("medium");
    expect(screen.getByText("Medium", { selector: "span" })).toBeInTheDocument();

    await user.selectOptions(select, "high");
    expect(onChange).toHaveBeenCalledWith("high");
    expect(screen.getByText("High", { selector: "span" })).toBeInTheDocument();
  });

  it("supports optgroup children and explicit displayLabel override", async () => {
    const user = userEvent.setup();
    const { rerender } = render(
      <Select aria-label="Target" defaultValue="b">
        <optgroup label="Group 1">
          <option value="a">Alpha</option>
          <option value="b">Beta</option>
        </optgroup>
      </Select>
    );

    expect(screen.getByText("Beta", { selector: "span" })).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Target"), "a");
    expect(screen.getByText("Alpha", { selector: "span" })).toBeInTheDocument();

    rerender(
      <Select aria-label="Target" value="a" onChange={vi.fn()} displayLabel="Custom Label">
        <option value="a">Alpha</option>
      </Select>
    );
    expect(screen.getByText("Custom Label")).toBeInTheDocument();
  });

  it("reflects disabled state on the underlying select", () => {
    render(
      <Select aria-label="State" value="open" disabled onChange={vi.fn()}>
        <option value="open">Open</option>
      </Select>
    );

    expect(screen.getByLabelText("State")).toBeDisabled();
  });
});
