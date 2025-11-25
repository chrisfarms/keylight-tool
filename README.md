# keylight-tool

## overview

CLI tool to discover & control Elgato Key Lights on the local network.

## build

```
go build -o ./keylight-tool .
```

## usage

```
./keylight-tool  -help
Usage of ./keylight-tool:
  -brightness int
        Set brightness (3-100) (default -1)
  -debug
        Enable debug output
  -light string
        Turn lights on or off (on/off)
  -only string
        Only target specific lights (comma-separated names)
  -temp int
        Set color temperature in Kelvin (2900-7000) (default -1)

```
