# Party Quiz

A quiz for friends and family in one room. Questions appear on the TV and everyone answers on their own phone.

![A question on the TV](docs/screenshot-1.png)
![The winners](docs/screenshot-2.png)

## What it has

- 56 questions about Christmas, Lithuania, the world, science, animals, technology and more
- Players join by scanning a QR code; no app and no account needed
- Every phone picks its own language: Lithuanian, Russian or English
- Faster answers score more, and correct answers in a row earn a bonus
- Up to 40 players, each with their own little monster

## Download

Get the file for your computer from [Releases](../../releases/latest).

| Computer | File | How to open |
|---|---|---|
| Windows | `Party-Quiz-Windows.exe` | Double-click. If Windows warns you, choose "More info", then "Run anyway". Allow **private networks** when the firewall asks |
| Mac with Intel, macOS 10.13 or newer | `Party-Quiz-mac-intel.zip` | Unzip, right-click, "Open" |
| Mac with Apple chip | `Party-Quiz-mac-arm64.zip` | Unzip, right-click, "Open". On macOS 15 or newer allow it in System Settings, Privacy & Security |
| Linux | `Party-Quiz-linux.zip` | Unzip and run |

## Play

1. Start the program. The quiz screen opens in the browser.
2. Show it on the TV with an HDMI cable, or open the address from the program window (it ends in `/tv`) in the TV's browser.
3. Guests scan the QR code. Phones must be on the same Wi-Fi as the computer.
4. Press Start. Space or Enter moves on. The first player who joined can also start and skip from their phone.

## Build from source

Needs Go 1.20 or newer: `go build`. Questions are in `questions.json`; the first answer in each list is the correct one, and the program shuffles them.

## License

[MIT](LICENSE) for the code. The Unbounded and Rubik fonts are under the SIL Open Font License 1.1.
