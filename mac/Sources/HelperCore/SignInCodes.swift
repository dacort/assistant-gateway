import Foundation

/// Finds messages that could let someone into an account: one-time codes and
/// links that sign in or reset a password. It would rather hold back a door
/// code or a delivery PIN than let one of those through.
enum SignInCodes {
    static func found(in text: String) -> Bool {
        let text = text.replacingOccurrences(of: harmless, with: " ", options: .regularExpression)
        func has(_ pattern: String) -> Bool { text.range(of: pattern, options: .regularExpression) != nil }
        if has(autofill) || has(labelled) || has(alone) { return true }
        if has(words), has(number) || has(spacedNumber) { return true }
        return has(accountWords) && has(link)
    }

    static func hasNumber(_ text: String) -> Bool {
        [number, spacedNumber].contains { text.range(of: $0, options: .regularExpression) != nil }
    }

    /// Codes that don't open anything. The rest of the message still counts.
    private static let harmless =
        #"(?i)\b(zip|postal|post|area|country|promo|promotion(al)?|discount|coupon|dress|source|qr|bar|error|offer|referral)[- ]?codes?\b"#

    /// The last line of a code that Safari can fill in: "@example.com #123456".
    private static let autofill = #"(?m)@[\w.-]+\s+#\w{3,}"#

    /// Nothing but a number, which is how people pass a code on.
    private static let alone = #"^[^\w$€£]*(\d{4,8}|\d{3}[ -]\d{3}|\d{4}[ -]\d{4}|\d( \d){3,7})[^\w$€£]*$"#

    private static let words =
        #"(?i)(?<!\p{L})(codes?|passcode|password|otp|totp|pin|2fa|mfa|tan|verif\p{L}*|authenti\p{L}*|one[- ]?time|two[- ]?(factor|step)|sign(ing)?[- ]?in|log(ging)?[- ]?in|c[oó]digo|codice|kod|contraseña|\p{L}*code|код\p{L}*|пароль)(?!\p{L})|验证码|驗證碼|校验码|確認コード|認証コード|認証番号|인증\s?번호|인증\s?코드"#

    /// Four to eight digits that aren't money, a date or the end of a phone number.
    private static let number =
        #"(?<![\d$€£])(?<!\d[.,/-])(?<!\d{3}[ .-])(?<!\d{3}\) )\d{4,8}(?!\d)(?![.,:/-]\d)"#
    /// "123 456", "123-456", "12-34-56", "1234 5678" or "1 2 3 4 5 6".
    private static let spacedNumber =
        #"(?<![\d$€£])(?<!\d[ .-])(\d{3}[ -]\d{3}|\d{2}[ -]\d{2}[ -]\d{2}|\d{4}[ -]\d{4}|\d( \d){3,7})(?!\d)(?![ .-]\d)"#

    /// Codes with letters: "code is KX7Q2P", "KX7Q2P is your code", "G-123456 is your".
    private static let labelled =
        #"(?i:\b(code|passcode|password|pin|otp)\b\s*(is|:|=)?\s*)(?=[A-Z0-9-]*\d)(?=[A-Z0-9-]*[A-Z])[A-Z0-9-]{4,12}\b|(?i:\b(code|passcode|otp)(\s+is|\s*:)\s*)[A-Z]{5,10}\b|\b(?=[A-Z0-9-]*\d)[A-Z0-9-]{5,12}\s+(?i:is your\b)"#

    private static let accountWords =
        #"(?i)\b(reset|recover\w*|password|passcode|verify|verification|confirm your|activate|magic link|sign(ing)?[- ]?in|log(ging)?[- ]?in)\b"#
    private static let link = #"(?i)https?://|\b[a-z0-9-]+(\.[a-z0-9-]+)*\.[a-z]{2,}/\S"#
}
