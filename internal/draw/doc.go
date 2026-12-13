// Package draw attributes metered draws to the tanks. It does not detect
// draws: the meter does (package meter), and its litres are the volume.
// For each ended draw it works out which tank supplied it, the delivered
// temperature, the energy used, and a probe heat-balance volume that is
// only a cross-check of the meter's.
//
// It is pure: no I/O, no goroutines, no wall clock. Time is event time,
// from the sweeps, the meter's events and Tick. docs/DECISIONS.md has the
// measurements behind each rule.
//
// # The arithmetic
//
// Tank k's litres are its heat lost over what a litre from its own outlet
// carries: lost_k / (c × (outlet_peak_k − T_cold)). Shares are those
// normalised over the tanks. The outlet peak is the outlet probe's highest
// reading during the draw: at rest that probe is heat-sunk by the pipe and
// reads low, and its peak during flow is the true top. The system's outlet
// temperature is the share-weighted peak, and the heat balance is the
// total heat lost over what a litre at that temperature carries. With the
// shares and the total from one sweep (the balance sweep, below) that is
// the tanks' litres summed.
//
// # Which sweeps
//
// Before: each tank's last sweep before the first litre's closing. The
// probes lag the meter by up to a minute, so it is still the tank before
// the draw.
//
// After: the probes keep moving for minutes after a big draw although no
// water moves once the last litre is in. A lower probe keeps falling as
// the cold water settles, and an inlet probe warms back as its fitting
// recovers, so the total heat lost reads short at first. That is the
// picture completing, not heat moving. So the shares, the tanks' litres,
// each tank's LostKWh, the energy and the heat balance come from the
// balance sweep: each tank's first sweep at or after the last litre +
// BalanceSweepDelay, when the total has closed.
//
// The share sweep (the last litre + ShareSweepDelay, past the probes'
// lag) gives the outlet peaks and inlet drops (the peak's window ends
// there, before the outlet re-warms from its fitting), EarlyLostKWh, and
// the fallback shares: a next draw starting before the balance sweep cuts
// it at the last sweep before its first litre (interrupted), and then, or
// when a tank has no balance sweep, the shares come from the share sweep
// (shares_early).
//
// The Attributor gives each draw in two stages: StageEnded once the meter
// has ended it and every tank's share sweep is in (the engine's
// draw_ended, which carries none of the attribution), and StageBalanced
// with the attribution at the balance sweep (draw_balanced).
//
// # When the balance is unreliable
//
// Reasons lists why; Reliable is true when there are none.
//   - masked by a reheat: the programmer's HW was on at any moment from the
//     first before sweep to the last balance sweep, or a tank's stored
//     energy rose by more than GainKWh over that window. The cold inlet sits
//     in the coil zone, so a reheat warms what the draw brings in. (The
//     heat source is inferred from what the tanks do, never from CH.)
//   - HW unknown (hw_unknown) at any moment of that window, including no
//     HW input at all: a reheat can't be ruled out, so unknown can't count
//     as off.
//   - small: under MinReliableLitres. On small draws the inlet probe's
//     transient dip dominates.
//   - thermocline: at the before sweep, a tank's low gap probe below
//     ThermoclineC and its high one at or above it. Gaps names the pairs by
//     probe position. A cold layer between them is invisible to the
//     interpolated profile. A gap probe with no reading leaves this
//     unchecked (gap_unread).
//   - a tank missing a before, share or balance sweep (too far from its
//     target, MaxSweepGap), the next draw interrupting, the shares taken
//     early, or no heat lost.
//
// A masked draw (a reheat, or HW unknown) has no shares: a reheat heats
// whichever tank its coil is in, so the split would measure the coil, not
// the pipework. Its losses, outlet peaks, energy and heat balance are
// still given (the outlet and the balance use the nominal split; they are
// unreliable anyway). A tank missing any sweep leaves every share unknown,
// not just its own: normalising over the others would hand them the whole
// draw. A tank without an outlet reading during the draw uses its before
// sweep's profile top instead, and says so (OutletFromProfile).
//
// # Limitations
//
//   - The thermocline rule checks the before sweep only. A draw that ends
//     with its cold layer inside a gap has the same blur in its balance
//     sweep.
//   - A pair whose top probe is the heat-sunk outlet, or a return fitting,
//     would flag the fitting rather than a cold layer, so Gaps leaves such
//     pairs out.
//   - Standing loss over the window is not modelled (a litre's worth or
//     less).
//   - On small draws the split scatters from 0 to 1: the inlet probe's dip
//     and the outlet warming to its true reading are as large as the draw.
package draw
