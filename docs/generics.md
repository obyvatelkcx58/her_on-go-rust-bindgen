# Generics

Go generics exist only at compile time, so no generic code crosses the C ABI. The shim names each instance in Go
source (`streams.Collect[int](v0)`), which makes the Go compiler instantiate it. Rust gets a concrete type or
function for each instance, named after its type arguments.

```mermaid
flowchart TD
    used["an instance the API uses:<br/>codec.NewFloat32Codec returns Codec[float32]"] --> found["found while converting the types of the API"]
    flag["-instantiate 'Zip[string,int]'"] --> parse["go/parser: the expression<br/>type arguments resolved in the scope of the package"]
    parse --> inst["types.Instantiate"]
    found & inst --> same{"an identical instance bound already?<br/>Codec[byte] is Codec[uint8]"}
    same -->|"yes"| reuse["the same Rust type"]
    same -->|"no"| name["Rust name: name + type argument names<br/>CodecFloat32, zip_string_int, or the =Name of -instantiate"]
    name --> shim["shim: exports that call the instance<br/>gointerop_streams__Zip_StringInt calls Zip[string, int]"]
    name --> rs["Rust: a type or fn of its own,<br/>documented as the instance of the generic Go code"]
    shim & rs --> types["its own types go through the same conversion:<br/>Pair[string,int] values become PairStringInt"]
```

| Go | Rust |
| --- | --- |
| `Collect[int](c <-chan int) []int` | `collect_int(c: &dyn RecvChan<i64>) -> Vec<i64>` |
| `Zip[string, int](keys []string, values []int) []Pair[string, int]` | `zip_string_int(keys: &[&str], values: &[i64]) -> Vec<PairStringInt>` |
| `Codec[float32]`, a type the API returns | `CodecFloat32`, with the methods and fields of that instance |

A generic type or function without an instance is not bound. The report lists it, so the next generation can add
an `-instantiate` for it.
