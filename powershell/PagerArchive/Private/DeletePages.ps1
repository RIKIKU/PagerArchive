# Changes that would delete stored pages (R96e, ADR 0072): adding an alias to
# a template with "Don't store pages" on, moving one onto it, or an import
# that does. The API refuses them with 409 confirm_delete_pages and the count
# until they're confirmed. Here they're asked about as ConfirmImpact High.

function Get-PaDeleteMessage {
    <#
    .SYNOPSIS
    The question asked before a change deletes stored pages.
    #>
    [CmdletBinding()]
    [OutputType([string])]
    param(
        # How many stored pages the change deletes.
        [Parameter(Mandatory)]
        [long] $Pages,

        # What the change is about, e.g. an alias's capcode and name.
        [Parameter(Mandatory)]
        [string] $Target
    )
    $noun = if ($Pages -eq 1) { 'page' } else { 'pages' }
    "This deletes $Pages stored $noun ($Target), as their template's pages aren't stored. Deleted pages can't be brought back; backups keep them until they age out."
}

function Confirm-PaPageDeletion {
    <#
    .SYNOPSIS
    Asks before a change deletes stored pages, as ConfirmImpact High does.

    .DESCRIPTION
    Its own ShouldProcess at ConfirmImpact High, so it asks even where the
    command's own question (Medium) isn't asked. It takes the caller's
    -WhatIf and -Confirm, as their preference variables: -WhatIf says the
    count and returns $false; -Confirm:$false, or $ConfirmPreference
    'None', goes ahead without asking. A caller's -Force passes
    -Confirm:$false. Returns whether to go ahead.
    #>
    [CmdletBinding(SupportsShouldProcess, ConfirmImpact = 'High')]
    [OutputType([bool])]
    param(
        # How many stored pages the change deletes.
        [Parameter(Mandatory)]
        [long] $Pages,

        # What the change is about, e.g. an alias's capcode and name.
        [Parameter(Mandatory)]
        [string] $Target
    )
    $message = Get-PaDeleteMessage -Pages $Pages -Target $Target
    $PSCmdlet.ShouldProcess($message, "$message Go ahead?", 'Delete stored pages')
}

function Test-PaConfirmDelete {
    <#
    .SYNOPSIS
    Whether an API reply is the 409 that asks to confirm deleting pages.
    #>
    [CmdletBinding()]
    [OutputType([bool])]
    param(
        # The API's reply.
        [AllowNull()]
        [object] $Reply
    )
    $null -ne $Reply -and $Reply -is [psobject] -and $Reply.PSObject.Properties['code'] -and $Reply.code -eq 'confirm_delete_pages'
}

function Invoke-PaAliasChange {
    <#
    .SYNOPSIS
    Adds or changes an alias, asking first if it deletes stored pages.

    .DESCRIPTION
    Sends the change. If the API answers that it would delete stored pages
    (409 confirm_delete_pages), asks with the count (Confirm-PaPageDeletion)
    and, if confirmed, sends it again with confirm_delete. Any other refusal
    is thrown as an ErrorRecord, as Invoke-PaApi throws it. Returns Done
    (whether the change was made: $false when declined) and Reply (the
    API's reply).
    #>
    [CmdletBinding()]
    [OutputType([pscustomobject])]
    param(
        # POST (add) or PUT (change).
        [Parameter(Mandatory)]
        [string] $Method,

        # The API path.
        [Parameter(Mandatory)]
        [string] $Path,

        # The alias as the API takes it.
        [Parameter(Mandatory)]
        [hashtable] $Body,

        # The alias, as the question names it.
        [Parameter(Mandatory)]
        [string] $Target,

        # Go ahead without asking (the caller's -Force without -Confirm).
        [switch] $Force
    )
    $reply = Invoke-PaApi -Method $Method -Path $Path -Body $Body -Accept 409
    if (-not (Test-PaConfirmDelete -Reply $reply)) {
        if ($reply -is [psobject] -and $reply.PSObject.Properties['code'] -and $reply.PSObject.Properties['error']) {
            # Another 409, such as a duplicate: as Invoke-PaApi throws it.
            throw (New-PaErrorRecord -ErrorId $reply.code -Status 409 -Message $reply.error)
        }
        return [pscustomobject]@{ Done = $true; Reply = $reply }
    }
    $ask = @{ Pages = [long]$reply.pages; Target = $Target }
    if ($Force) { $ask.Confirm = $false }
    if (-not (Confirm-PaPageDeletion @ask)) {
        return [pscustomobject]@{ Done = $false; Reply = $null }
    }
    $confirmed = $Body.Clone()
    $confirmed.confirm_delete = $true
    [pscustomobject]@{ Done = $true; Reply = (Invoke-PaApi -Method $Method -Path $Path -Body $confirmed) }
}

function Get-PaAliasBody {
    <#
    .SYNOPSIS
    An alias as it is now, with Set-PagerArchiveAlias's changes, as the API takes it.
    #>
    [CmdletBinding()]
    [OutputType([hashtable])]
    param(
        # The alias's API path.
        [Parameter(Mandatory)]
        [string] $Path,

        # The new template's Id; $null for none (text only).
        [AllowNull()]
        [object] $TemplateId,

        # The new ignored flag; $null leaves it.
        [AllowNull()]
        [Nullable[bool]] $Ignored,

        # Set the template to -TemplateId.
        [switch] $SetTemplate
    )
    $current = Invoke-PaApi -Method GET -Path $Path
    $body = @{
        pattern     = $current.pattern
        name        = $current.name
        template_id = $current.template_id
        ignored     = [bool]$current.ignored
    }
    if ($SetTemplate) { $body.template_id = $TemplateId }
    if ($null -ne $Ignored) { $body.ignored = [bool]$Ignored }
    $body
}

function Get-PaAliasDryRun {
    <#
    .SYNOPSIS
    How many stored pages an alias add or change would delete, changing nothing.

    .DESCRIPTION
    The API's dry run (dry_run), for -WhatIf. A change it would refuse is
    thrown as an ErrorRecord.
    #>
    [CmdletBinding()]
    [OutputType([long])]
    param(
        # POST (add) or PUT (change).
        [Parameter(Mandatory)]
        [string] $Method,

        # The API path.
        [Parameter(Mandatory)]
        [string] $Path,

        # The alias as the API takes it.
        [Parameter(Mandatory)]
        [hashtable] $Body
    )
    $dry = $Body.Clone()
    $dry.dry_run = $true
    [long](Invoke-PaApi -Method $Method -Path $Path -Body $dry).pages_to_delete
}
