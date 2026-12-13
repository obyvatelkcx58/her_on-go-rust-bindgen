# Channels

The channel types are part of the core crate and are generic: `Receiver<T>`, `Sender<T>` and `Chan<T>`. The core
knows nothing about element types, though. Each binding generates a static table of operations (`ChanOps<T>`) for
every element type its API uses, pointing to exports of its shim. A channel value is a handle plus a reference to
that table.

```mermaid
flowchart LR
    subgraph core["core crate"]
        rx["Receiver of T, Sender of T, Chan of T:<br/>handle + static ChanOps of T"]
        fut["Recv, SendFuture: futures"]
    end
    subgraph binding["binding crate"]
        ops["static CHAN1: ChanOps of i64<br/>recv, start, take, send, start_send, close, make"]
    end
    subgraph shim["Go shim of the binding"]
        ex["gointerop_lib__chan1_recv, _start, _take,<br/>_send, _start_send, _close, _make"]
    end
    subgraph rt["Go runtime of the core"]
        g["ChanRecv, ChanSend, ChanClose,<br/>StartRecv, StartSend"]
    end
    rx & fut -->|"function pointers"| ops --> ex --> g
```

```mermaid
flowchart TD
    call["recv, try_recv, recv_timeout,<br/>send, try_send, send_timeout"] --> t{"timeout"}
    t -->|"recv, send: -1"| block["Go blocks the calling thread:<br/>c #lt;- v, v := #lt;-c"]
    t -->|"try: 0"| sel["select with default"]
    t -->|"timeout: ns"| timer["select with a time.Timer"]
    block & sel & timer --> state["state: none, done or closed<br/>a send on a closed channel is closed, not a Go panic"]
```

## recv_async and send_async

```mermaid
sequenceDiagram
    participant R as Rust: Recv future
    participant X as Go shim: chan1_start, chan1_take
    participant O as Go: goroutine of the RecvOp
    R->>X: first poll: chan1_recv with timeout 0
    alt a value is ready, or the channel is closed
        X-->>R: Poll::Ready, no goroutine
    else nothing yet
        R->>X: chan1_start(ch, wake, data)
        X->>O: gi.StartRecv: go select on the channel or op.cancel
        X-->>R: handle of the op, Poll::Pending
        O->>O: v, ok := receive
        O->>R: gointerop_call_wake(wake, data)
        R->>X: next poll: chan1_take(op)
        X-->>R: state and value: Poll::Ready
    end
```

Dropping a `Recv` or a `SendFuture` before it is ready closes `op.cancel` (`gointerop_op_cancel`). The goroutine
stops waiting and calls `wake` once to give back its reference. A value received at that moment is lost, as with any
cancelled receive. `SendFuture` gives the value back in its error if the channel is closed.

A channel whose element type Rust receives in a different form than it sends (interfaces, errors) has no
`send` (`ChanOps::send` is `None`), so its Rust type can only receive.
