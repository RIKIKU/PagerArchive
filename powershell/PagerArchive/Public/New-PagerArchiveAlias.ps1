function New-PagerArchiveAlias {
    <#
    .SYNOPSIS
    Adds an alias.

    .DESCRIPTION
    Adds an alias for a capcode, or for a pattern of capcodes with % (any
    run of characters) and _ (one character), with a name and, optionally,
    a template (R27, R53). Each capcode or pattern has one alias: adding a
    second is refused, naming the existing one (R27a). Alias names are
    unique, ignoring letter case: a name another alias has, in any case, is
    refused, naming that alias (R27b). Its pages are
    re-parsed in the background, and the change is recorded in the alias's
    history as yours (R57).

    On a template with "Don't store pages" on (R96e), the alias deletes the
    pages already stored for the capcodes it covers. Then it asks first, as
    ConfirmImpact High does, with the count; No adds nothing. -Force or
    -Confirm:$false goes ahead without asking, and -WhatIf says the count
    and changes nothing.

    .EXAMPLE
    New-PagerArchiveAlias -Pattern 0100005 -Name 'Station 5' -Template 'Example Fire'

    .EXAMPLE
    New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service' -WhatIf

    What if: Performing the operation "Add alias" on target "0200005 (Test pager five)".
    What if: This deletes 12 stored pages (0200005 (Test pager five)), as their template's pages aren't stored. Deleted pages can't be brought back; backups keep them until they age out.

    .EXAMPLE
    New-PagerArchiveAlias -Pattern '0500%' -Name 'Network test pages' -Ignored

    Pages to 0500000-0599999 are stored and shown in full, but hidden from
    the default message list.

    .INPUTS
    System.Management.Automation.PSObject. Objects with Pattern, Name,
    Template and Ignored properties.

    .OUTPUTS
    PagerArchive.Alias. The alias added.

    .LINK
    Get-PagerArchiveAlias

    .LINK
    Import-PagerArchiveAlias
    #>
    [CmdletBinding(SupportsShouldProcess, ConfirmImpact = 'Medium')]
    [OutputType('PagerArchive.Alias')]
    param(
        # The capcode (1 to 7 digits), or a pattern with % and _. No
        # PowerShell wildcards.
        [Parameter(Mandatory, Position = 0, ValueFromPipelineByPropertyName)]
        [Alias('Capcode')]
        [ValidateNotNullOrEmpty()]
        [string] $Pattern,

        # The alias's name, 1 to 100 characters. No wildcards.
        [Parameter(Mandatory, Position = 1, ValueFromPipelineByPropertyName)]
        [ValidateNotNullOrEmpty()]
        [string] $Name,

        # The template's name. Default: none (text only). No wildcards.
        [Parameter(ValueFromPipelineByPropertyName)]
        [AllowEmptyString()]
        [ArgumentCompleter([PagerArchiveCompleter])]
        [string] $Template,

        # Hide its pages from the default message list (R27). Off by
        # default.
        [Parameter(ValueFromPipelineByPropertyName)]
        [PagerArchiveBoolTransformation()]
        [switch] $Ignored,

        # Delete the stored pages the alias brings under a template with
        # "Don't store pages" on without asking (R96e). Without it, that
        # asks as ConfirmImpact High does, with the count, unless
        # -Confirm:$false is given. Off by default.
        [switch] $Force
    )
    begin {
        $templates = $null
        $noAsk = $Force -and -not ($PSBoundParameters.ContainsKey('Confirm') -and $PSBoundParameters['Confirm'])
    }
    process {
        $target = "$Pattern ($Name)"
        try {
            $templateId = $null
            if ($Template) {
                if ($null -eq $templates) { $templates = @(Get-PaTemplateList) }
                $templateId = (Find-PaTemplate -Name $Template -From $templates).Id
            }
            $body = @{ pattern = $Pattern; name = $Name; template_id = $templateId; ignored = [bool]$Ignored }
            if (-not $PSCmdlet.ShouldProcess($target, 'Add alias')) {
                # -WhatIf also says how many stored pages it would delete.
                if ($WhatIfPreference -and $templateId) {
                    $pages = Get-PaAliasDryRun -Method POST -Path '/api/v1/admin/aliases' -Body $body
                    if ($pages -gt 0) { $null = Confirm-PaPageDeletion -Pages $pages -Target $target }
                }
                return
            }
            $result = Invoke-PaAliasChange -Method POST -Path '/api/v1/admin/aliases' -Body $body -Target $target -Force:$noAsk
            if (-not $result.Done) {
                return
            }
            Get-PaAliasList -Search $Name | Where-Object -FilterScript { $_.Id -eq $result.Reply.id }
        } catch {
            $PSCmdlet.WriteError((Copy-PaErrorRecord -ErrorRecord $_ -TargetObject $Pattern))
        }
    }
}
